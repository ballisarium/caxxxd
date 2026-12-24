"""Takes the original of a cover where a site keeps one next to the sizes it shows.

caxxxd lends this to yt-dlp for the time of one download. RULES comes from original.go.
"""
import re

from yt_dlp.networking import HEADRequest
from yt_dlp.postprocessor.common import PostProcessor

RULES = []
KINDS = {'image/jpeg': 'jpg', 'image/png': 'png', 'image/webp': 'webp'}


class CaxxxdCoverPP(PostProcessor):
    def __init__(self, downloader=None, limit=None):
        super().__init__(downloader)
        self.limit = int(limit or 0)

    def report_progress(self, s):
        """Says nothing: the file is not being worked on yet."""

    def run(self, info):
        for thumbnail in reversed(info.get('thumbnails') or []):
            for pattern, replacement in RULES:
                address, found = re.subn(pattern, replacement, thumbnail.get('url') or '')
                if found:
                    # yt-dlp tries the last one first and goes back when it does not load.
                    others = [t for t in info['thumbnails'] if t is not thumbnail]
                    info['thumbnails'] = [*others, thumbnail, *self.original(address, thumbnail)]
                    return [], info
        return [], info

    def original(self, address, thumbnail):
        """The picture behind the address, or nothing. A cover is never worth the download."""
        try:
            answer = self._downloader.urlopen(HEADRequest(address, headers=thumbnail.get('http_headers') or {}))
            kind = KINDS.get((answer.headers.get('Content-Type') or '').partition(';')[0].strip().lower())
            size = int(answer.headers.get('Content-Length') or 0)
        except Exception:
            return
        if kind and size and not (self.limit and size > self.limit):
            yield {'url': address, 'id': 'original', 'ext': kind, 'filesize': size}
