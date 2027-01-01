import http.server, json, os, time
last = ['']; n = [int(time.time())]
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(s):
        raw = s.rfile.read(int(s.headers['Content-Length'])); res = True
        if s.path.endswith('/sendPhoto'):
            j = raw[raw.index(b'\xff\xd8'):raw.rindex(b'\xff\xd9') + 2]
            with open('tg.log', 'a') as f: f.write('(photo, %d KB)\n' % (len(j) // 1024))
            b = {}
        else:
            b = json.loads(raw)
        bot = s.path.split('/')[1][3:].split(':')[0]
        if s.path.endswith('/getMe'):
            res = {'username': 'bot_' + bot}
        elif s.path.endswith('/getUpdates'):
            res = []
            for _ in range(20):
                if os.path.exists('cmd.txt'):
                    t = open('cmd.txt').read().strip(); os.remove('cmd.txt'); n[0] += 1
                    who = 5
                    if t.startswith('STRANGER '): who, t = 6, t[9:]
                    if t == 'YES':
                        res = [{'update_id': n[0], 'callback_query': {'id': 'q', 'from': {'id': 5}, 'data': last[0], 'message': {'message_id': 1, 'chat': {'id': 5}}}}]
                    else:
                        res = [{'update_id': n[0], 'message': {'message_id': 1, 'from': {'id': who}, 'chat': {'id': who, 'type': 'private', 'first_name': 'Tester', 'username': 'tester%d' % who}, 'date': int(time.time()), 'text': t}}]
                    break
                time.sleep(0.25)
        elif s.path.endswith('/deleteMessage'):
            with open('tg.log', 'a') as f: f.write('(password message deleted)\n')
        elif 'text' in b:
            if 'reply_markup' in b: last[0] = b['reply_markup']['inline_keyboard'][0][0]['callback_data']
            tag = '' if bot == 'T' else 'bot %s: ' % bot
            with open('tg.log', 'a', encoding='utf-8') as f: f.write(tag + b['text'].replace('\n', '\n      ') + '\n')
        o = json.dumps({'ok': True, 'result': res}).encode()
        s.send_response(200); s.send_header('Content-Length', str(len(o))); s.end_headers(); s.wfile.write(o)
    def do_GET(s):
        base = 'http://127.0.0.1:8099/files/'
        if s.path.startswith('/releases'):
            o = json.dumps([{'tag_name': 'v9.9.9', 'assets': [{'name': n, 'browser_download_url': base + n} for n in ('new.exe', 'new.exe.sig')]}]).encode()
        else:
            o = open('files/' + os.path.basename(s.path), 'rb').read()
        s.send_response(200); s.send_header('Content-Length', str(len(o))); s.end_headers(); s.wfile.write(o)
    def log_message(*a): pass
http.server.ThreadingHTTPServer(('127.0.0.1', 8099), H).serve_forever()
