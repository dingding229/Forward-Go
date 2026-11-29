import http.server
import sys
import time

no_delay = '--no-delay' in sys.argv

class ReleaseFixture(http.server.SimpleHTTPRequestHandler):
    def do_GET(self):
        if not no_delay and self.path.endswith('forward-go-panel-linux-amd64.tar.gz'):
            time.sleep(3)
        super().do_GET()

    def log_message(self, *args):
        pass

root = sys.argv[1]
with http.server.ThreadingHTTPServer(('127.0.0.1', 18617), lambda *a, **kw: ReleaseFixture(*a, directory=root, **kw)) as server:
    server.serve_forever()
