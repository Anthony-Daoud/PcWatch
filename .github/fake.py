import http.server, json
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(s):
        b = json.loads(s.rfile.read(int(s.headers['Content-Length'])))
        with open('tg.log', 'a', encoding='utf-8') as f: f.write(b.get('text', '').replace('\n', ' | ') + '\n')
        o = b'{"ok":true,"result":{}}'
        s.send_response(200); s.send_header('Content-Length', str(len(o))); s.end_headers(); s.wfile.write(o)
    def log_message(*a): pass
http.server.HTTPServer(('127.0.0.1', 8099), H).serve_forever()
