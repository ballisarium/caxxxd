package domain

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

const maxTimecodeSeconds = int64(1<<63 - 1)

var rangeDashes = strings.NewReplacer("–", "-", "—", "-", "−", "-")

// IsTimeRange reports whether the text is meant as both ends and not as one time.
func IsTimeRange(input string) bool { return strings.Contains(rangeDashes.Replace(input), "-") }

// TimeRange is one download interval in whole seconds. yt-dlp and
// ffmpeg may resolve the actual cut to keyframes, but the requested bounds are
// kept exact for validation and command construction.
type TimeRange struct {
	Start int64
	End   int64
}

// ParseTimeRange parses START-END where each endpoint is SS, MM:SS, or
// HH:MM:SS. Whitespace around the range separator and the longer dashes that text
// is printed with are accepted for copy/paste convenience.
func ParseTimeRange(input string) (TimeRange, error) {
	parts := strings.Split(rangeDashes.Replace(strings.TrimSpace(input)), "-")
	if len(parts) != 2 {
		return TimeRange{}, errors.New("write both ends, for example 5:30-6:20")
	}

	start, err := ParseTimecode(parts[0])
	if err != nil {
		return TimeRange{}, fmt.Errorf("the start: %w", err)
	}
	end, err := ParseTimecode(parts[1])
	if err != nil {
		return TimeRange{}, fmt.Errorf("the end: %w", err)
	}

	rangeValue := TimeRange{Start: start, End: end}
	if err := rangeValue.Validate(); err != nil {
		return TimeRange{}, err
	}
	return rangeValue, nil
}

// Validate checks the relationship between the two endpoints without needing
// metadata. A zero-length section is not a useful download.
func (r TimeRange) Validate() error {
	if r.Start < 0 || r.End < 0 {
		return errors.New("a time cannot be negative")
	}
	if r.Start >= r.End {
		return errors.New("the end has to come after the start")
	}
	return nil
}

// ValidateDuration makes sure the requested endpoint fits inside the media
// item whose metadata has just been fetched. Most items end in the middle of a
// second, and the end of that second is the end of the item.
func (r TimeRange) ValidateDuration(duration float64) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return errors.New("the site does not say how long the item is, so a part of it cannot be chosen")
	}
	if float64(r.End) > math.Ceil(duration) {
		return fmt.Errorf("%s is past the end of the item, which is at %s", formatTimecode(r.End), formatTimecode(int64(duration+0.5)))
	}
	return nil
}

// Selector is the value yt-dlp expects for a time-based --download-sections
// argument. The leading star distinguishes a time range from a chapter name.
func (r TimeRange) Selector() string {
	return "*" + r.String()
}

func (r TimeRange) String() string {
	return formatTimecode(r.Start) + "-" + formatTimecode(r.End)
}

// ParseTimecode accepts whole seconds, MM:SS, or HH:MM:SS.
func ParseTimecode(input string) (int64, error) {
	value := strings.TrimSpace(input)
	if value == "" {
		return 0, errors.New("the time is missing")
	}

	parts := strings.Split(value, ":")
	switch len(parts) {
	case 1:
		return parseTimecodeComponent(parts[0], "seconds")
	case 2:
		minutes, err := parseTimecodeComponent(parts[0], "minutes")
		if err != nil {
			return 0, err
		}
		seconds, err := parseTimecodeComponent(parts[1], "seconds")
		if err != nil {
			return 0, err
		}
		if seconds > 59 {
			return 0, errors.New("seconds go up to 59")
		}
		return combineTimecode(0, minutes, seconds)
	case 3:
		hours, err := parseTimecodeComponent(parts[0], "hours")
		if err != nil {
			return 0, err
		}
		minutes, err := parseTimecodeComponent(parts[1], "minutes")
		if err != nil {
			return 0, err
		}
		seconds, err := parseTimecodeComponent(parts[2], "seconds")
		if err != nil {
			return 0, err
		}
		if minutes > 59 {
			return 0, errors.New("minutes go up to 59 when there are hours")
		}
		if seconds > 59 {
			return 0, errors.New("seconds go up to 59")
		}
		return combineTimecode(hours, minutes, seconds)
	default:
		return 0, errors.New("write it as 90, 1:30, or 1:02:30")
	}
}

func parseTimecodeComponent(input, name string) (int64, error) {
	if strings.HasPrefix(strings.TrimSpace(input), "+") {
		return 0, fmt.Errorf("%s must be a whole number", name)
	}
	value, err := strconv.ParseInt(strings.TrimSpace(input), 10, 64)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("%s must be a whole number", name)
	}
	return value, nil
}

func combineTimecode(hours, minutes, seconds int64) (int64, error) {
	if hours > maxTimecodeSeconds/3600 {
		return 0, errors.New("the time is too large")
	}
	total := hours * 3600
	if minutes > (maxTimecodeSeconds-total)/60 {
		return 0, errors.New("the time is too large")
	}
	total += minutes * 60
	if seconds > maxTimecodeSeconds-total {
		return 0, errors.New("the time is too large")
	}
	return total + seconds, nil
}

func formatTimecode(seconds int64) string {
	hours := seconds / 3600
	minutes := (seconds % 3600) / 60
	rest := seconds % 60
	if hours > 0 {
		return fmt.Sprintf("%d:%02d:%02d", hours, minutes, rest)
	}
	return fmt.Sprintf("%d:%02d", minutes, rest)
}
