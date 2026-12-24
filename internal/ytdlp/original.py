"""Takes the original of a cover where a site keeps one next to the sizes it shows.

caxxxd lends this to yt-dlp for the time of one download. RULES comes from original.go.
"""
import os
import re

from yt_dlp.networking import HEADRequest
from yt_dlp.networking.exceptions import HTTPError
from yt_dlp.postprocessor.common import PostProcessor
from yt_dlp.utils import replace_extension

RULES = []
KINDS = {'image/jpeg': 'jpg', 'image/png': 'png', 'image/webp': 'webp'}
# Seconds a server has to answer in. The sound waits for it.
PATIENCE = 6
ASKED = '_caxxxd_original'


class CaxxxdCoverPP(PostProcessor):
    def __init__(self, downloader=None, limit=None):
        super().__init__(downloader)
        # Without a limit it is there to clear up.
        self.limit = limit and int(limit)
        self.answers = {}
        self.silent = False

    def report_progress(self, s):
        """Says nothing: the file is not being worked on yet."""

    def run(self, info):
        if self.limit is None:
            if ASKED in info:
                self.clear(info)
            return [], info
        for thumbnail in reversed(info.get('thumbnails') or []):
            for pattern, replacement in RULES:
                address, found = re.subn(pattern, replacement, thumbnail.get('url') or '')
                if found:
                    # yt-dlp tries the last one first and goes back when it does not load.
                    others = [t for t in info['thumbnails'] if t is not thumbnail]
                    if address not in self.answers:
                        # The songs of an album share one.
                        self.answers[address] = self.original(address, thumbnail)
                    info['thumbnails'] = [*others, thumbnail]
                    if self.answers[address]:
                        info['thumbnails'].append(dict(self.answers[address]))
                        info[ASKED] = self.answers[address]['ext']
                    return [], info
        return [], info

    def original(self, address, thumbnail):
        """The picture behind the address, or nothing. A cover is never worth the download."""
        if self.silent:
            return None
        try:
            answer = self._downloader.urlopen(HEADRequest(
                address, headers=thumbnail.get('http_headers') or {}, extensions={'timeout': PATIENCE}))
            kind = KINDS.get((answer.headers.get('Content-Type') or '').partition(';')[0].strip().lower())
            size = int(answer.headers.get('Content-Length') or 0)
        except HTTPError:
            return None
        except Exception:
            self.silent = True
            return None
        if kind and size and not (self.limit and size > self.limit):
            return {'url': address, 'id': 'original', 'ext': kind, 'filesize': size}
        return None

    def clear(self, info):
        """Takes away the half of an original that broke off. yt-dlp has gone on to another
        picture then, and leaves this one behind when the other has another name."""
        thumbnails = info.get('thumbnails') or []
        if any(t.get('id') == 'original' for t in thumbnails):
            return
        try:
            half = replace_extension(self._downloader.prepare_filename(info, 'temp'), info[ASKED], info.get('ext'))
            if not any(t.get('filepath') == half for t in thumbnails):
                os.remove(half)
        except Exception:
            pass
