import http.server
import sys
import time

class ReleaseFixture(http.server.SimpleHTTPRequestHandler):
    def do_GET(self):
        if self.path.endswith('forward-go-panel-linux-amd64.tar.gz'):
            # Give the browser a chance to observe and capture an actual download.
            time.sleep(3)
        super().do_GET()

    def log_message(self, *args):
        pass

root = sys.argv[1]
with http.server.ThreadingHTTPServer(('127.0.0.1', 18617), lambda *a, **kw: ReleaseFixture(*a, directory=root, **kw)) as server:
    server.serve_forever()
