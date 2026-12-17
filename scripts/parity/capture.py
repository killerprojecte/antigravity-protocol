#!/usr/bin/env python3
"""Observe the real executable against synthetic services in a loopback-only netns.

Invocation MUST use: unshare --user --map-root-user --net python3 scripts/parity/capture.py ...
No real tokens are used. An isolated filesystem is installed with bubblewrap.
All requests terminate in this local test server; production endpoints are not contacted.
Raw request bodies are analysis intermediates, not redistribution artifacts.
"""
import argparse
import base64
from datetime import datetime, timedelta, timezone
import fcntl
import gzip
import hashlib
import http.server
import json
import os
from pathlib import Path
import socket
import ssl
import struct
import subprocess
import threading
import time
import urllib.parse


def file_sha256(path):
    digest = hashlib.sha256()
    with path.open('rb') as source:
        while block := source.read(1024 * 1024):
            digest.update(block)
    return digest.hexdigest()


def prepare_network():
    names = [line.split(':', 1)[0].strip() for line in Path('/proc/net/dev').read_text().splitlines()[2:]]
    if names != ['lo'] or len(Path('/proc/net/route').read_text().splitlines()) > 1:
        raise RuntimeError('Refusing to run outside an empty loopback-only network namespace')
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
        req = struct.pack('16sH14s', b'lo', 0, b'')
        flags = struct.unpack('16sH14s', fcntl.ioctl(sock.fileno(), 0x8913, req))[1]
        fcntl.ioctl(sock.fileno(), 0x8914, struct.pack('16sH14s', b'lo', flags | 1, b''))


def certificate(directory, hosts):
    from cryptography import x509
    from cryptography.hazmat.primitives import hashes, serialization
    from cryptography.hazmat.primitives.asymmetric import rsa
    from cryptography.x509.oid import NameOID
    import ipaddress
    key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    name = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, 'Antigravity isolated protocol fixture')])
    now = datetime.now(timezone.utc)
    cert = (x509.CertificateBuilder().subject_name(name).issuer_name(name)
            .public_key(key.public_key()).serial_number(x509.random_serial_number())
            .not_valid_before(now - timedelta(days=1)).not_valid_after(now + timedelta(days=2))
            .add_extension(x509.BasicConstraints(ca=True, path_length=0), critical=True)
            .add_extension(x509.SubjectAlternativeName(
                [x509.DNSName(host) for host in hosts] + [x509.IPAddress(ipaddress.ip_address('127.0.0.1'))]), False)
            .sign(key, hashes.SHA256()))
    certfile, keyfile = directory / 'fixture-ca.pem', directory / 'fixture-key.pem'
    certfile.write_bytes(cert.public_bytes(serialization.Encoding.PEM))
    keyfile.write_bytes(key.private_bytes(serialization.Encoding.PEM, serialization.PrivateFormat.PKCS8,
                                         serialization.NoEncryption()))
    keyfile.chmod(0o600)
    return certfile, keyfile


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser()
    parser.add_argument('--target', required=True)
    parser.add_argument('--out', required=True)
    parser.add_argument('--timeout', type=float, default=20)
    parser.add_argument('--provider', choices=['cloudcode', 'gemini'], default='cloudcode')
    parser.add_argument('--expired', action='store_true')
    parser.add_argument('--free-tier', action='store_true')
    parser.add_argument('--scenario', choices=['simple', 'tool', 'subagent', 'snapshots', 'done', 'orchestrator'], default='simple')
    parser.add_argument('--child-fork', action='store_true')
    parser.add_argument('--fresh-identity', action='store_true')
    parser.add_argument('--quiet', action='store_true')
    parser.add_argument('--stdin-data')
    parser.add_argument('--thinking-level', type=int, default=0)
    parser.add_argument('--refresh-without-rotation', action='store_true')
    parser.add_argument('--unauthorized-once', action='store_true')
    parser.add_argument('--fixture-response', help='Optional JSON file mapping path actions to response objects')
    parser.add_argument('--fixture-case', help='Select a cases[].id and its fixture_response from a sanitized audit golden')
    parser.add_argument('--env', action='append', default=[])
    parser.add_argument('args', nargs=argparse.REMAINDER)
    args = parser.parse_args()
    prepare_network()
    target = Path(args.target).resolve(strict=True)
    out = Path(args.out).resolve()
    out.mkdir(parents=True, exist_ok=True)
    home, etc, work = out / 'home', out / 'etc', out / 'workspace'
    for folder in (home, etc, work):
        folder.mkdir(exist_ok=True)
    (work / 'fixture.txt').write_text('FIXTURE_FILE_CONTENT\n')
    hosts = ['localhost', 'cloudcode-pa.googleapis.com', 'daily-cloudcode-pa.sandbox.googleapis.com',
             'daily-cloudcode-pa.googleapis.com', 'autopush-cloudcode-pa.sandbox.googleapis.com',
             'aicode.googleapis.com', 'businessaicode.googleapis.com', 'oauth2.googleapis.com',
             'www.googleapis.com', 'accounts.google.com', 'generativelanguage.googleapis.com',
             'antigravity.google', 'antigravity.googleapis.com', 'play.googleapis.com',
             'firebaseremoteconfig.googleapis.com', 'firebaselogging-pa.googleapis.com']
    (etc / 'hosts').write_text('127.0.0.1 ' + ' '.join(hosts) + '\n')
    (etc / 'resolv.conf').write_text('nameserver 127.0.0.1\noptions timeout:1 attempts:1\n')
    (etc / 'nsswitch.conf').write_text('hosts: files dns\n')
    certfile, keyfile = certificate(etc, hosts)
    for config in (home / '.gemini', home / '.gemini' / 'antigravity-cli',
                   home / '.config' / 'antigravity', home / '.antigravity'):
        config.mkdir(parents=True, exist_ok=True)
        for prefix in ['antigravity', 'jetski-cli']:
            fixture_token = {
                'token': {'access_token': 'fixture-access-' + prefix, 'token_type': 'Bearer',
                          'refresh_token': 'fixture-refresh-' + prefix,
                          'expiry': '2020-01-01T00:00:00Z' if args.expired else '2099-01-01T00:00:00Z'},
                'auth_method': 'consumer', 'id_token_email': 'fixture@example.invalid',
                'project_id': 'fixture-project', 'user_tier': 'standard-tier',
            }
            if args.fresh_identity:
                fixture_token.pop('project_id')
                fixture_token.pop('user_tier')
            (config / (prefix + '-oauth-token')).write_text(json.dumps(fixture_token))
            (config / (prefix + '-oauth-token')).chmod(0o600)
    records, lock, counts = [], threading.Lock(), {}
    canned = json.loads(Path(args.fixture_response).read_text()) if args.fixture_response else {}
    if args.fixture_case:
        selected = [case for case in canned.get('cases', []) if case.get('id') == args.fixture_case]
        if len(selected) != 1:
            raise ValueError('--fixture-case must select exactly one golden case')
        canned = selected[0]['fixture_response']

    class Handler(http.server.BaseHTTPRequestHandler):
        protocol_version = 'HTTP/1.1'

        def log_message(self, *_):
            pass

        def parse_request(self):
            real = self.rfile
            class Recorder:
                def __init__(self, fp): self.fp, self.lines = fp, []
                def readline(self, *args):
                    value = self.fp.readline(*args); self.lines.append(value); return value
            record = Recorder(real)
            self.rfile = record
            try: ok = super().parse_request()
            finally: self.rfile = real
            self.raw_headers = self.raw_requestline + b''.join(record.lines)
            return ok

        def handle_request(self):
            length = int(self.headers.get('Content-Length', '0'))
            body = self.rfile.read(length)
            if self.headers.get('Transfer-Encoding', '').lower() == 'chunked':
                chunks = []
                while True:
                    size = int(self.rfile.readline().strip().split(b';')[0], 16)
                    if not size:
                        self.rfile.readline()
                        break
                    chunks.append(self.rfile.read(size)); self.rfile.read(2)
                body = b''.join(chunks)
            decoded = gzip.decompress(body) if self.headers.get('Content-Encoding') == 'gzip' else body
            entry = {'index': len(records), 'method': self.command, 'path': self.path,
                     'http_version': self.request_version, 'headers': list(self.headers.items()),
                     'body_bytes': len(body), 'decoded_bytes': len(decoded),
                     'body_sha256': hashlib.sha256(body).hexdigest(),
                     'body': decoded.decode('utf-8', errors='replace'),
                     'raw_http_headers': self.raw_headers.decode('latin1'),
                     'wire_body_base64': base64.b64encode(body).decode(),
                     'connection': str(self.client_address),
                     'tls_version': self.connection.version(),
                     'tls_cipher': self.connection.cipher(),
                     'tls_alpn': self.connection.selected_alpn_protocol()}
            with lock:
                entry['index'] = len(records)
                entry['time_ns'] = time.monotonic_ns()
                records.append(entry)
                (out / 'requests-raw.json').write_text(json.dumps(records, indent=2, ensure_ascii=False))
            action = self.path.split(':', 1)[-1].split('?', 1)[0]
            with lock:
                counts[action] = counts.get(action, 0) + 1
                action_count = counts[action]
            status, content_type = 200, 'application/json'
            if action in canned:
                payload = canned[action]
            elif self.path.startswith('/token'):
                payload = {'access_token': 'fixture-refreshed-access', 'refresh_token': 'fixture-refreshed-refresh',
                           'token_type': 'Bearer', 'expires_in': 3600,
                           'scope': 'https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/aicode openid'}
                if args.refresh_without_rotation:
                    payload.pop('refresh_token')
            elif 'userinfo' in self.path:
                payload = {'email': 'fixture@example.invalid', 'verified_email': True, 'id': 'fixture-user'}
            elif action == 'listExperiments' and args.scenario == 'subagent':
                payload = {'flags': [{'name': 'invoke-subagent-config',
                                      'stringValue': json.dumps({'enabled': True, 'allowFork': True})}]}
            elif action == 'listExperiments' and args.scenario == 'orchestrator':
                payload = {'flags': [{'name': 'plan-execute-config',
                                      'stringValue': json.dumps({'executionModel': 312})}]}
            elif action == 'loadCodeAssist':
                payload = {'cloudaicompanionProject': 'fixture-project',
                           'currentTier': {'id': 'standard-tier', 'name': 'Fixture', 'isDefault': True},
                           'allowedTiers': [{'id': 'standard-tier', 'name': 'Fixture', 'isDefault': True}]}
                if not args.free_tier:
                    payload['paidTier'] = {'id': 'g1-pro-tier', 'name': 'Fixture Pro'}
            elif action == 'fetchAvailableModels':
                details = {'displayName': 'Fixture Gemini', 'supportsImages': True, 'supportsThinking': True,
                           'supportsThoughtCirculation': True, 'maxTokens': 1048576, 'maxOutputTokens': 8192,
                           'thinkingBudget': 1024, 'toolResponseKey': 'output',
                           'model': 'MODEL_GOOGLE_GEMINI_2_5_PRO',
                           'apiProvider': 'API_PROVIDER_INTERNAL', 'modelProvider': 'MODEL_PROVIDER_GOOGLE'}
                if args.thinking_level:
                    details['thinkingLevel'] = args.thinking_level
                payload = {'models': {'gemini-3-pro-high': details, 'gemini-3-pro': details,
                                      'gemini-2.5-pro': details,
                                      'gemini-2.5-flash': dict(details, model='MODEL_GOOGLE_GEMINI_2_5_FLASH')},
                           'defaultAgentModelId': 'gemini-3-pro-high',
                           'agentModelSorts': [{'displayName': 'Fixture', 'groups': [
                               {'displayName': 'Fixture', 'modelIds': ['gemini-3-pro-high', 'gemini-2.5-flash']}]}],
                           'tieredModelIds': {'pro': ['gemini-3-pro-high'], 'flash': ['gemini-2.5-flash'],
                                             'flashLite': ['gemini-2.5-flash']}}
            elif action == 'streamGenerateContent':
                parts = [{'text': 'FIXTURE_OK'}]
                if args.scenario == 'tool' and action_count == 1:
                    parts = [{'text': 'FIXTURE_THOUGHT', 'thought': True,
                              'thoughtSignature': 'Zml4dHVyZS1zaWduYXR1cmU='},
                             {'functionCall': {'id': 'fixture-call-1', 'name': 'read_file',
                                               'args': {'Path': '/work/fixture.txt'}},
                              'thoughtSignature': 'Zml4dHVyZS1jYWxsLXNpZw=='}]
                if args.scenario == 'subagent' and action_count == 1:
                    parts = [{'functionCall': {'id': 'fixture-child-call-1', 'name': 'invoke_subagent',
                                               'args': {'TypeName': 'self', 'Role': 'Fixture Worker',
                                                        'Prompt': 'Return exactly CHILD_FIXTURE_OK'}}}]
                    if args.child_fork:
                        parts[0]['functionCall']['args']['Fork'] = True
                elif args.scenario == 'subagent':
                    incoming = json.loads(decoded)
                    text_parts = [p.get('text', '') for c in incoming.get('request', {}).get('contents', [])
                                  for p in c.get('parts', [])]
                    is_child = any('Return exactly CHILD_FIXTURE_OK' in text for text in text_parts)
                    parts = [{'text': 'CHILD_FIXTURE_OK' if is_child else 'PARENT_FIXTURE_OK'}]
                    if not is_child:
                        time.sleep(1)
                if args.scenario == 'orchestrator' and action_count == 1:
                    parts = [{'functionCall': {'id': 'fixture-plan-call-1', 'name': 'exit_plan_mode',
                                               'args': {'plan': 'Read /work/fixture.txt and report the result.'}}}]
                elif args.scenario == 'orchestrator' and action_count == 2:
                    parts = [{'functionCall': {'id': 'fixture-handback-call-1', 'name': 'enter_plan_mode',
                                               'args': {'reason': 'Fixture execution completed.'}}}]
                inner = {'candidates': [{'content': {'role': 'model', 'parts': parts},
                                         'finishReason': 'STOP', 'index': 0}],
                         'usageMetadata': {'promptTokenCount': 10, 'candidatesTokenCount': 2, 'totalTokenCount': 12},
                         'modelVersion': 'fixture-model-v1', 'responseId': 'fixture-response-1'}
                payload = {'response': inner, 'traceId': 'fixture-trace-1'} if '/v1internal' in self.path else inner
                content_type = 'text/event-stream'
            elif action == 'onboardUser':
                payload = {'name': 'operations/fixture-operation', 'done': True,
                           'response': {'@type': 'type.googleapis.com/google.internal.cloud.code.v1internal.OnboardUserResponse',
                                        'cloudaicompanionProject': {'id': 'fixture-project'}}}
            elif 'list' in action.lower() or 'fetch' in action.lower() or 'retrieve' in action.lower():
                payload = {}
            else:
                status, payload = 404, {'error': {'code': 404, 'status': 'NOT_FOUND', 'message': 'Offline fixture has no route'}}
            if args.unauthorized_once and action == 'loadCodeAssist' and action_count == 1:
                status, payload = 401, {'error': {'code': 401, 'status': 'UNAUTHENTICATED', 'message': 'Fixture retry challenge'}}
            encoded = json.dumps(payload, separators=(',', ':')).encode()
            if content_type == 'text/event-stream':
                encoded = b'data: ' + encoded + b'\n\n'
                if args.scenario == 'snapshots':
                    first_inner = {'candidates': [{'content': {'role': 'model', 'parts': [{'text': 'FIXTURE_'}]}, 'index': 0}],
                                   'usageMetadata': {'promptTokenCount': 10, 'candidatesTokenCount': 1, 'totalTokenCount': 11}}
                    payload['response']['candidates'][0]['content']['parts'] = [{'text': 'OK'}]
                    encoded = (b'data: ' + json.dumps({'response': first_inner}).encode() + b'\n\n' +
                               b'data: ' + json.dumps(payload).encode() + b'\n\n')
                elif args.scenario == 'done':
                    encoded = b'data: [DONE]\n\n'
            # Synthetic responses can exercise multiple legs without ever
            # contacting an external server. The last entry repeats at EOF.
            sequence = canned.get('__response_sequences__', {}).get(action)
            if sequence is None and action == 'streamGenerateContent':
                sequence = canned.get('__wire_sequence__')
            extra_headers, truncate = {}, False
            chunks = []
            if sequence is not None:
                if not sequence:
                    raise ValueError('fixture response sequence must not be empty')
                spec = sequence[min(action_count - 1, len(sequence) - 1)]
                status = spec.get('status', 200)
                content_type = spec.get('content_type', 'application/json' if 'json' in spec else 'text/event-stream')
                extra_headers, truncate = spec.get('headers', {}), spec.get('truncate', False)
                if 'chunks' in spec:
                    # Unlike sleep_before_response, delay reads after headers have arrived.
                    chunks = [(part.get('delay', 0), part['raw'].encode()) for part in spec['chunks']]
                    encoded = b''.join(data for _, data in chunks)
                elif 'raw' in spec:
                    encoded = spec['raw'].encode()
                elif 'json' in spec:
                    encoded = json.dumps(spec['json'], separators=(',', ':')).encode()
                else:
                    encoded = b''.join(b'data: ' + json.dumps(event, separators=(',', ':')).encode() + b'\n\n'
                                       for event in spec.get('events', []))
                if 'sleep_before_response' in spec:
                    time.sleep(spec['sleep_before_response'])
            with lock:
                entry['response_status'] = status
                entry['response_content_type'] = content_type
                entry['response_body'] = encoded.decode(errors='replace')
                (out / 'requests-raw.json').write_text(json.dumps(records, indent=2, ensure_ascii=False))
            self.send_response(status)
            self.send_header('Content-Type', content_type)
            self.send_header('Content-Length', str(len(encoded) + (100000 if truncate else 0)))
            for name, value in extra_headers.items():
                self.send_header(name, str(value))
            self.send_header('Connection', 'close')
            self.end_headers()
            try:
                for delay, data in chunks or [(0, encoded)]:
                    if delay:
                        time.sleep(delay)
                    self.wfile.write(data)
                    if chunks:
                        with lock:
                            entry.setdefault('chunk_times_ns', []).append(time.monotonic_ns())
            except (BrokenPipeError, ConnectionResetError):
                pass

        do_GET = handle_request
        do_POST = handle_request

    tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    tls.load_cert_chain(certfile, keyfile)
    tls.set_alpn_protocols(['h2', 'http/1.1'])
    hellos = []

    class CaptureServer(http.server.ThreadingHTTPServer):
        def get_request(self):
            conn, addr = self.socket.accept()
            conn.settimeout(5)
            deadline = time.monotonic() + 5
            data = b''
            while time.monotonic() < deadline:
                data = conn.recv(65536, socket.MSG_PEEK)
                if len(data) >= 5 and len(data) >= 5 + int.from_bytes(data[3:5], 'big'):
                    break
                time.sleep(.001)
            with lock:
                hellos.append({'connection': str(addr),
                               'client_hello': data[:5 + int.from_bytes(data[3:5], 'big')].hex()})
                (out / 'tls-client-hellos.json').write_text(json.dumps(hellos, indent=2))
            return tls.wrap_socket(conn, server_side=True), addr

    server = CaptureServer(('127.0.0.1', 443), Handler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    target_args = args.args[1:] if args.args[:1] == ['--'] else args.args
    env = {'HOME': '/home/agy', 'PATH': '/usr/bin', 'LANG': 'C.UTF-8', 'TERM': 'dumb',
           'GOMAXPROCS': '2', 'SSL_CERT_FILE': '/etc/fixture-ca.pem',
           'AGY_CLI_FORCE_FILE_TOKEN_STORAGE': '1', 'AGY_UNIFIED_LOGIN': '0',
           'USE_AICODE': 'false', 'NO_PROXY': '*'}
    if args.provider == 'gemini':
        env['GEMINI_API_KEY'] = 'fixture-api-key'
    for item in args.env:
        key, value = item.split('=', 1)
        env[key] = value
    command = ['/usr/bin/bwrap', '--unshare-pid', '--unshare-ipc', '--unshare-uts',
               '--new-session', '--die-with-parent', '--cap-drop', 'ALL', '--clearenv']
    for key, value in env.items():
        command += ['--setenv', key, value]
    command += ['--ro-bind', '/usr', '/usr', '--symlink', 'usr/lib', '/lib',
                '--symlink', 'usr/lib64', '/lib64', '--symlink', 'usr/bin', '/bin',
                '--proc', '/proc', '--dev', '/dev', '--tmpfs', '/tmp', '--dir', '/home',
                '--bind', str(home), '/home/agy', '--ro-bind', str(etc), '/etc',
                '--bind', str(work), '/work', '--dir', '/opt', '--ro-bind', str(target), '/opt/antigravity',
                '--chdir', '/work', '/opt/antigravity', *target_args]
    start = time.monotonic()
    try:
        input_kwargs = {'input': args.stdin_data.encode()} if args.stdin_data is not None else {'stdin': subprocess.DEVNULL}
        result = subprocess.run(command, capture_output=True, timeout=args.timeout,
                                env={'PATH': '/usr/bin'}, **input_kwargs)
        meta = {'returncode': result.returncode, 'timed_out': False}
        stdout, stderr = result.stdout, result.stderr
    except subprocess.TimeoutExpired as exc:
        meta = {'returncode': None, 'timed_out': True}
        stdout, stderr = exc.stdout or b'', exc.stderr or b''
    server.shutdown()
    (out / 'requests-raw.json').write_text(json.dumps(records, indent=2, ensure_ascii=False))
    (out / 'stdout.txt').write_bytes(stdout)
    (out / 'stderr.txt').write_bytes(stderr)
    meta.update({'elapsed_seconds': round(time.monotonic() - start, 3), 'request_count': len(records),
                 'target_args': target_args, 'interfaces': ['lo'], 'external_routes': [],
                 'credentials': 'synthetic fixture only', 'server_advertised_alpn': ['h2', 'http/1.1'],
                 'target_sha256': file_sha256(target),
                 'capture_format': 1, 'server_forces_connection_close': True})
    (out / 'meta.json').write_text(json.dumps(meta, indent=2))
    print(json.dumps(meta))
    if args.quiet:
        return
    print('STDOUT', stdout[:12000].decode(errors='replace'))
    print('STDERR', stderr[:12000].decode(errors='replace'))
    print('REQUESTS', json.dumps([{'method': r['method'], 'host': dict(r['headers']).get('Host'),
                                  'path': r['path'], 'decoded_bytes': r['decoded_bytes']} for r in records]))


if __name__ == '__main__':
    main()
