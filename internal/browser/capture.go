package browser

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

type request struct {
	referer, origin, agent string
	url                    string
	source                 string
	// manifest is the kind of playlist the answer is, or unnamedManifest when
	// only its text can tell. The text is read while it is short enough.
	manifest string
	received int64
}

const unnamedManifest = "?"

type resource struct {
	Candidate
	url string
	request
	session string // The player, which knows how long the media is.
	page    string // The tab it plays in. The player may be a frame or a worker.
	title   string
	naming  bool
	live    bool // A playlist that goes on growing.
	chosen  bool // A download was prepared from it, and may still be waiting.
}

func (r resource) stream() bool { return r.Kind == "HLS" || r.Kind == "DASH" }

// maxResources keeps the list, and the work done on it, bounded.
const maxResources = 200

func autoAttachParams() map[string]any {
	return map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}
}

func (s *Session) event(msg packet) {
	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()
	switch msg.Method {
	case "Target.attachedToTarget":
		var p struct {
			SessionID  string `json:"sessionId"`
			TargetInfo struct {
				TargetID string `json:"targetId"`
				OpenerID string `json:"openerId"`
				Type     string `json:"type"`
			} `json:"targetInfo"`
		}
		if json.Unmarshal(msg.Params, &p) != nil {
			return
		}
		s.mu.Lock()
		if s.borrowed {
			_, nested := s.sessions[msg.SessionID]
			if !s.targets[p.TargetInfo.TargetID] && !s.targets[p.TargetInfo.OpenerID] && !nested {
				s.mu.Unlock()
				go func() {
					_ = conn.call(context.Background(), p.SessionID, "Runtime.runIfWaitingForDebugger", map[string]any{}, nil)
					_ = conn.call(context.Background(), "", "Target.detachFromTarget", map[string]any{"sessionId": p.SessionID}, nil)
				}()
				return
			}
			s.targets[p.TargetInfo.TargetID] = true
		}
		if s.sessions == nil {
			s.sessions = make(map[string]target)
		}
		s.sessions[p.SessionID] = target{kind: p.TargetInfo.Type, parent: msg.SessionID}
		s.mu.Unlock()
		go func() {
			ctx := context.Background()
			// Auto-attachment is recursive: cross-origin iframes and workers
			// must be enabled before allowing their scripts to run. A paused
			// service worker answers nothing until it runs, so all three go out
			// before the first answer is waited for.
			enabled := conn.send(ctx, p.SessionID, "Network.enable", map[string]any{}, nil)
			nested := conn.send(ctx, p.SessionID, "Target.setAutoAttach", autoAttachParams(), nil)
			resumed := conn.send(ctx, p.SessionID, "Runtime.runIfWaitingForDebugger", map[string]any{}, nil)
			// Only the tab the capture opened has to work, and openPage waits for
			// that one. The others come and go with the page.
			err := errors.Join(enabled(), nested(), resumed())
			select {
			case s.ready <- attached{p.TargetInfo.TargetID, p.SessionID, err}:
			case <-conn.done:
			}
		}()
	case "Target.detachedFromTarget":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(msg.Params, &p) != nil {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		gone, known := s.sessions[p.SessionID]
		delete(s.sessions, p.SessionID)
		if known && gone.kind == "page" && s.anyPage() == "" {
			s.failure = errTabClosed
		}
	case "Network.requestWillBeSent":
		var p struct {
			RequestID   string `json:"requestId"`
			DocumentURL string `json:"documentURL"`
			Request     struct {
				Headers map[string]string `json:"headers"`
				URL     string            `json:"url"`
			} `json:"request"`
		}
		if json.Unmarshal(msg.Params, &p) != nil {
			return
		}
		r := request{}
		r.url = p.Request.URL
		if page, err := url.Parse(p.DocumentURL); err == nil {
			r.source = page.Hostname()
		}
		for key, value := range p.Request.Headers {
			switch strings.ToLower(key) {
			case "referer":
				r.referer = value
			case "origin":
				r.origin = value
			case "user-agent":
				r.agent = value
			}
		}
		s.mu.Lock()
		if len(s.requests) < 8192 {
			s.requests[msg.SessionID+":"+p.RequestID] = r
		}
		s.mu.Unlock()
	case "Network.responseReceived":
		var p struct {
			RequestID string `json:"requestId"`
			Type      string `json:"type"`
			Response  struct {
				URL      string         `json:"url"`
				MimeType string         `json:"mimeType"`
				Status   int            `json:"status"`
				Headers  map[string]any `json:"headers"`
			} `json:"response"`
		}
		if json.Unmarshal(msg.Params, &p) != nil || p.Response.Status < 200 || p.Response.Status >= 300 {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		r := s.requests[msg.SessionID+":"+p.RequestID]
		r.url = p.Response.URL
		if r.source == "" {
			if page, err := url.Parse(r.referer); err == nil {
				r.source = page.Hostname()
			}
		}
		kind := mediaKind(p.Response.URL, p.Response.MimeType)
		switch {
		case kind == "HLS" || kind == "DASH":
			r.manifest = kind
		case kind == "" && untyped(p.Type, p.Response.MimeType):
			r.manifest = unnamedManifest
		}
		if s.requests == nil {
			s.requests = make(map[string]request)
		}
		if len(s.requests) < 8192 {
			s.requests[msg.SessionID+":"+p.RequestID] = r
		}
		if kind != "" {
			s.observe(kind, r, responseSize(p.Response.Status, p.Response.Headers), msg.SessionID)
		}
	case "Network.dataReceived":
		var p struct {
			RequestID  string `json:"requestId"`
			DataLength int64  `json:"dataLength"`
		}
		if json.Unmarshal(msg.Params, &p) != nil {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if r := s.requests[msg.SessionID+":"+p.RequestID]; r.manifest != "" {
			r.received += p.DataLength
			s.requests[msg.SessionID+":"+p.RequestID] = r
		}
	case "Network.loadingFinished", "Network.loadingFailed":
		var p struct {
			RequestID string `json:"requestId"`
		}
		if json.Unmarshal(msg.Params, &p) != nil {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		r := s.requests[msg.SessionID+":"+p.RequestID]
		delete(s.requests, msg.SessionID+":"+p.RequestID)
		// A longer answer would not fit into one browser message either.
		if r.manifest != "" && r.received <= maxManifestBodyBytes && msg.Method == "Network.loadingFinished" && conn != nil {
			go s.readManifest(conn, msg.SessionID, p.RequestID, r)
		}
	}
}

// anyPage is a tab of this capture that is still open. Caller holds s.mu.
func (s *Session) anyPage() string {
	for session, target := range s.sessions {
		if target.kind == "page" {
			return session
		}
	}
	return ""
}

// nearest goes from a session to the ones it was found from, until one watches
// a target of a wanted kind. Caller holds s.mu.
func (s *Session) nearest(session string, kinds ...string) string {
	for range s.sessions { // No way up is longer than that.
		target := s.sessions[session]
		if slices.Contains(kinds, target.kind) {
			return session
		}
		session = target.parent
	}
	return ""
}

func (s *Session) readManifest(conn *connection, session, requestID string, r request) {
	var response struct {
		Body   string `json:"body"`
		Base64 bool   `json:"base64Encoded"`
	}
	if conn.call(context.Background(), session, "Network.getResponseBody", map[string]any{"requestId": requestID}, &response) != nil {
		return
	}
	if response.Base64 {
		body, err := base64.StdEncoding.DecodeString(response.Body)
		if err != nil {
			return
		}
		response.Body = string(body)
	}
	kind := r.manifest
	if kind == unnamedManifest {
		if kind = manifestKind(response.Body); kind == "" {
			return
		}
	}
	parsed := manifestSize(r.url, kind, response.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.manifest == unnamedManifest {
		s.observe(kind, r, 0, session)
	}
	s.learn(r.url, parsed)
}

// learn keeps what a playlist says, and lets go of the resources it explains.
// Caller holds s.mu.
func (s *Session) learn(rawURL string, manifest manifestEstimate) {
	at := slices.IndexFunc(s.items, func(item resource) bool { return item.url == rawURL })
	if at < 0 {
		return
	}
	if s.manifests == nil {
		s.manifests = make(map[string]manifestEstimate)
	}
	s.manifests[rawURL] = manifest
	s.items[at].live = manifest.Live

	// A page that was loaded again asks for the same playlist at a new address.
	// The row stays the one it was, and the address that works is the new one.
	fresh := s.items[at]
	for i := range s.items {
		item := &s.items[i]
		if i == at || fresh.chosen || item.Kind != fresh.Kind || !samePath(item.url, fresh.url) {
			continue
		}
		if known := s.manifests[item.url]; manifest.Live && known.Live || known.Identity != "" && known.Identity == manifest.Identity {
			s.renew(item, fresh)
			s.manifests[rawURL] = manifest
			s.name(item)
			s.items = slices.Delete(s.items, at, at+1)
			break
		}
	}
	s.items = slices.DeleteFunc(s.items, func(item resource) bool {
		return !item.chosen && item.url != rawURL && manifest.contains(item.url)
	})
	s.applyManifestMetadata()
}

// renew gives a resource the address and the context it was asked for with last.
// Caller holds s.mu.
func (s *Session) renew(item *resource, fresh resource) {
	if fresh.page == "" && item.page != "" {
		return // A service worker passing on what the page has asked for.
	}
	if item.url != fresh.url {
		if manifest, read := s.manifests[item.url]; read {
			delete(s.manifests, item.url)
			s.manifests[fresh.url] = manifest
		}
	}
	item.url, item.request, item.session, item.page, item.Source = fresh.url, fresh.request, fresh.session, fresh.page, fresh.Source
	if item.title == "" {
		item.title = fresh.title
	}
}

// Caller holds s.mu; recompute relationships after either parent or child arrives.
func (s *Session) applyManifestMetadata() {
	for i := range s.items {
		item := &s.items[i]
		if item.stream() {
			item.Codecs = ""
			item.Duration, item.Width, item.Height, item.Bitrate = 0, 0, 0, 0
			item.Size, item.Approximate = 0, false
		}
		manifest, ok := s.manifests[item.url]
		if !ok {
			continue
		}
		item.Size, item.Approximate = manifest.Bytes, !manifest.Exact
		if manifest.DurationSeconds > 0 {
			item.Duration = manifest.DurationSeconds
		}
		if manifest.Height > 0 {
			item.Width, item.Height = manifest.Width, manifest.Height
		}
		if manifest.Codecs != "" {
			item.Codecs = manifest.Codecs
		}
		for _, variant := range manifest.Variants {
			child := s.manifests[variant.URL]
			if variant.Height > item.Height {
				item.Width, item.Height, item.Codecs, item.Bitrate = variant.Width, variant.Height, variant.Codecs, variant.Bandwidth
			}
			if child.DurationSeconds > item.Duration {
				item.Duration = child.DurationSeconds
			}
			bytes := child.DurationSeconds * float64(variant.Bandwidth) / 8
			if bytes > 0 && bytes < float64(1<<63) && int64(bytes) > item.Size {
				item.Size = int64(bytes)
				item.Approximate = true
			}
		}
	}
}

// mediaKind names what a response is by its address and its type, or returns ""
// for what cannot be downloaded by itself.
func mediaKind(rawURL, mime string) string {
	if !ValidURL(rawURL) {
		return ""
	}
	u, _ := url.Parse(rawURL)
	ext := strings.ToLower(path.Ext(u.Path))
	mime = bareType(mime)
	switch {
	case ext == ".m3u8", mime == "application/vnd.apple.mpegurl", mime == "application/x-mpegurl", mime == "audio/mpegurl", mime == "audio/x-mpegurl":
		return "HLS"
	case ext == ".mpd", mime == "application/dash+xml":
		return "DASH"
	case ext == ".ts", ext == ".m4s", ext == ".cmfv", ext == ".cmfa", mime == "video/mp2t", strings.Contains(mime, "iso.segment"):
		return "" // Fragments alone are not complete, playable downloads.
	case ext == ".mp4", ext == ".webm", ext == ".mkv", ext == ".mov", ext == ".m4v", ext == ".mp3", ext == ".m4a", ext == ".ogg", ext == ".opus", ext == ".wav", ext == ".flac", ext == ".aac":
		return strings.ToUpper(strings.TrimPrefix(ext, "."))
	case strings.HasPrefix(mime, "video/"):
		return "VIDEO"
	case strings.HasPrefix(mime, "audio/"):
		return "AUDIO"
	}
	return ""
}

func bareType(mime string) string {
	return strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0]))
}

// untyped reports whether a script asked for something that may be a playlist
// though neither its address nor its type says so.
func untyped(requestType, mime string) bool {
	mime = bareType(mime)
	return (requestType == "Fetch" || requestType == "XHR") &&
		(mime == "" || strings.HasPrefix(mime, "text/") || mime == "application/octet-stream" || mime == "binary/octet-stream")
}

// observe enters a media response into the list, or into the row that already
// stands for it. Caller holds s.mu.
func (s *Session) observe(kind string, r request, size int64, session string) {
	u, err := url.Parse(r.url)
	if err != nil || !ValidURL(r.url) {
		return
	}
	for _, manifest := range s.manifests {
		if manifest.contains(r.url) {
			return
		}
	}
	// A worker asks on behalf of the document it was found from.
	page, player := s.nearest(session, "page"), s.nearest(session, "page", "iframe")
	if player == "" {
		player = session
	}
	fresh := resource{Candidate: Candidate{Kind: kind, Host: u.Hostname()}, url: r.url, request: r, session: player, page: page}
	if !fresh.stream() {
		fresh.Size = size
	}
	if s.sources == nil {
		s.sources = make(map[string]int)
	}
	if s.sources[player] == 0 {
		s.sources[player] = len(s.sources) + 1
	}
	fresh.Source = fmt.Sprintf("player %d", s.sources[player])
	if r.source != "" {
		fresh.Source += " · " + r.source
	}

	at := slices.IndexFunc(s.items, func(item resource) bool { return item.url == r.url })
	if at < 0 {
		at = slices.IndexFunc(s.items, func(item resource) bool {
			return item.Kind == kind && samePath(item.url, r.url) && (item.live || size > 0 && item.Size == size)
		})
	}
	if at < 0 {
		if at = s.add(fresh); at < 0 {
			return
		}
	} else {
		s.renew(&s.items[at], fresh)
		if fresh.Size > 0 {
			s.items[at].Size = fresh.Size
		}
	}
	s.name(&s.items[at])
}

// add puts a new resource into the list and returns its place, or -1 when there
// is no room. What plays last is usually what is wanted, so the smallest file
// makes way for it. Caller holds s.mu.
func (s *Session) add(fresh resource) int {
	if len(s.items) >= maxResources {
		smallest := -1
		for i, item := range s.items {
			if item.stream() || item.chosen || item.Size == 0 {
				continue
			}
			if smallest < 0 || item.Size < s.items[smallest].Size {
				smallest = i
			}
		}
		if smallest < 0 || fresh.Size > 0 && fresh.Size < s.items[smallest].Size {
			return -1
		}
		s.items = slices.Delete(s.items, smallest, smallest+1)
	}
	fresh.ID = s.nextID
	s.nextID++
	s.items = append(s.items, fresh)
	return len(s.items) - 1
}

func samePath(a, b string) bool {
	first, err := url.Parse(a)
	if err != nil {
		return false
	}
	second, err := url.Parse(b)
	return err == nil && first.Host == second.Host && first.Path == second.Path
}

// Candidates lists what can be downloaded. A master stands for its variants and
// its separate sound: yt-dlp reads them from it, and one of them alone would be
// saved without the other.
func (s *Session) Candidates() []Candidate {
	s.mu.Lock()
	defer s.mu.Unlock()
	inside := make(map[string]bool)
	for address, manifest := range s.manifests {
		for _, variant := range manifest.Variants {
			inside[variant.URL] = inside[variant.URL] || variant.URL != address
		}
		for _, rendition := range manifest.Renditions {
			inside[rendition] = inside[rendition] || rendition != address
		}
	}
	items := make([]Candidate, 0, len(s.items))
	read := make(map[int]bool) // Playlists, whose size may be unknown.
	for _, item := range s.items {
		if inside[item.url] {
			continue
		}
		read[item.ID] = s.manifests[item.url].playable()
		items = append(items, item.Candidate)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if read[items[i].ID] != read[items[j].ID] {
			return read[items[i].ID]
		}
		return items[i].Size > items[j].Size
	})
	return items
}

func responseSize(status int, headers map[string]any) int64 {
	value := func(name string) string {
		for key, v := range headers {
			if strings.EqualFold(key, name) {
				return fmt.Sprint(v)
			}
		}
		return ""
	}
	var raw string
	if status == 206 {
		rangeValue := value("content-range")
		if !strings.HasPrefix(rangeValue, "bytes ") {
			return 0
		}
		_, raw, _ = strings.Cut(rangeValue, "/")
	} else if status == 200 && (value("content-encoding") == "" || value("content-encoding") == "identity") {
		raw = value("content-length")
	}
	size, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || size < 0 {
		return 0
	}
	return size
}

// Prepare transfers domain-scoped cookies and the request's actual Referer,
// Origin, and User-Agent through private, temporary yt-dlp configuration.
// Authorization headers and cookies are never flattened into global headers.
func (s *Session) Prepare(ctx context.Context, id int) (Selection, error) {
	s.mu.Lock()
	at := slices.IndexFunc(s.items, func(item resource) bool { return item.ID == id })
	if at < 0 {
		s.mu.Unlock()
		return Selection{}, errors.New("select a captured media resource")
	}
	s.items[at].chosen = true
	item := s.items[at]
	page := item.page
	if s.sessions[page].kind != "page" {
		page = s.anyPage()
	}
	s.mu.Unlock()
	var jar struct {
		Cookies []struct {
			Name               string          `json:"name"`
			Value              string          `json:"value"`
			Domain             string          `json:"domain"`
			Path               string          `json:"path"`
			Secure             bool            `json:"secure"`
			Session            bool            `json:"session"`
			Expires            float64         `json:"expires"`
			PartitionKey       json.RawMessage `json:"partitionKey"`
			PartitionKeyOpaque bool            `json:"partitionKeyOpaque"`
		} `json:"cookies"`
	}
	cookieSession, cookieMethod, cookieParams := "", "Storage.getCookies", map[string]any{}
	if s.borrowed {
		if page == "" {
			return Selection{}, errTabClosed
		}
		cookieSession, cookieMethod, cookieParams = page, "Network.getCookies", map[string]any{"urls": []string{item.url}}
	}
	if err := s.conn.call(ctx, cookieSession, cookieMethod, cookieParams, &jar); err != nil {
		return Selection{}, err
	}
	var cookies strings.Builder
	cookies.WriteString("# Netscape HTTP Cookie File\n")
	for _, c := range jar.Cookies {
		// Partitioned cookies cannot be represented safely in a Netscape jar.
		if len(c.PartitionKey) > 0 || c.PartitionKeyOpaque || strings.ContainsAny(c.Name+c.Value+c.Domain+c.Path, "\t\r\n\x00") {
			continue
		}
		expires := int64(c.Expires)
		if c.Session || expires < 0 {
			expires = 0
		}
		fmt.Fprintf(&cookies, "%s\t%s\t%s\t%s\t%d\t%s\t%s\n", c.Domain,
			strings.ToUpper(strconv.FormatBool(strings.HasPrefix(c.Domain, "."))), c.Path,
			strings.ToUpper(strconv.FormatBool(c.Secure)), expires, c.Name, c.Value)
	}
	cookieFile := filepath.Join(s.directory, "download.cookies")
	if err := os.WriteFile(cookieFile, []byte(cookies.String()), 0o600); err != nil {
		return Selection{}, errors.New("could not prepare private browser cookies")
	}
	if item.agent == "" {
		var version struct {
			UserAgent string `json:"userAgent"`
		}
		if err := s.conn.call(ctx, "", "Browser.getVersion", map[string]any{}, &version); err != nil {
			return Selection{}, err
		}
		item.agent = version.UserAgent
	}
	// The arguments of a process are for every account on the Mac to read, so the
	// address goes to yt-dlp in a file, like the rest.
	addressFile := filepath.Join(s.directory, "download.url")
	if strings.ContainsFunc(item.url, unicode.IsSpace) {
		return Selection{}, errors.New("this address cannot be passed to yt-dlp")
	}
	if err := os.WriteFile(addressFile, []byte(item.url+"\n"), 0o600); err != nil {
		return Selection{}, errors.New("could not prepare the private media address")
	}
	var config strings.Builder
	config.WriteString("# coding: utf-8\n")
	writeOption := func(flag, value string) {
		// shlex-compatible quoting without interpreting backslashes or newlines.
		value = strings.ReplaceAll(value, "'", "'\"'\"'")
		fmt.Fprintf(&config, "%s '%s'\n", flag, value)
	}
	writeOption("--batch-file", addressFile)
	writeOption("--cookies", cookieFile)
	for _, option := range []struct{ flag, value string }{
		{"--referer", item.referer}, {"--user-agent", item.agent},
	} {
		if strings.ContainsAny(option.value, "\r\n\x00") {
			return Selection{}, errors.New("invalid browser request headers")
		}
		if option.value != "" {
			writeOption(option.flag, option.value)
		}
	}
	if item.origin != "" {
		if strings.ContainsAny(item.origin, "\r\n\x00") {
			return Selection{}, errors.New("invalid browser request headers")
		}
		writeOption("--add-headers", "Origin:"+item.origin)
	}
	// Extractors often derive a direct file's title from its private URL path.
	// Use the name of the page, and a local ID, before that metadata reaches the
	// terminal or disk.
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(item.url)))[:12]
	writeOption("--parse-metadata", titleRule(item.title))
	writeOption("--parse-metadata", digest+":%(id)s")
	writeOption("--parse-metadata", ":(?P<meta_purl>)")
	writeOption("--parse-metadata", ":(?P<meta_comment>)")
	configFile := filepath.Join(s.directory, "download.conf")
	if err := os.WriteFile(configFile, []byte(config.String()), 0o600); err != nil {
		return Selection{}, errors.New("could not prepare private download settings")
	}
	return Selection{URL: item.url, ConfigFile: configFile}, nil
}
