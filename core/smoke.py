#!/usr/bin/env python3
"""Exercise the built target, including readiness and overlap, on loopback."""
import contextlib
import os
import pathlib
import re
import socket
import subprocess
import sys
import tempfile
import threading
import time


def addr(sock):
    return f'127.0.0.1:{sock.getsockname()[1]}'


def get_port():
    with socket.socket() as s:
        s.bind(('127.0.0.1', 0))
        return s.getsockname()[1]


def tcp_server(group, prefix=b''):
    s=group.enter_context(socket.create_server(('127.0.0.1',0)))
    def serve():
        try:
            while True:
                c,_=s.accept()
                with c:
                    data=c.recv(128)
                    if data:c.sendall(prefix+data)
        except OSError:
            pass
    threading.Thread(target=serve,daemon=True).start()
    return addr(s)


def udp_server(group):
    s=group.enter_context(socket.socket(socket.AF_INET,socket.SOCK_DGRAM))
    s.bind(('127.0.0.1',0))
    def serve():
        try:
            while True:
                b,p=s.recvfrom(128); s.sendto(b,p)
        except OSError:
            pass
    threading.Thread(target=serve,daemon=True).start()
    return addr(s)


def exchange(port, proto='tcp'):
    sock=socket.socket(socket.AF_INET,socket.SOCK_DGRAM if proto=='udp' else socket.SOCK_STREAM)
    with sock:
        sock.settimeout(2)
        sock.connect(('127.0.0.1',port));sock.sendall(b'hello')
        data=sock.recv(128)
        while proto=='tcp' and len(data)<5 and data:
            nxt=sock.recv(128)
            if not nxt:break
            data+=nxt
        return data


def config(port, remote, rest=''):
    return f'[[tunnels]]\nbind="127.0.0.1:{port}"\ntarget="{remote}"\n{rest}\n'


def process(group, root, cmd, port, conf, expect):
    path=root/f'c{port}.toml';path.write_text(conf)
    ready=root/f'r{port}-{len(list(root.glob(f"r{port}-*")))}';ready.touch()
    log=group.enter_context((root/(ready.name+'.log')).open('w+'))
    p=subprocess.Popen([*cmd,'-c',str(path)],env={**os.environ,'FWD_CORE_READY_FILE':str(ready),'FWD_CORE_REUSE_PORT':'1','TOKIO_WORKER_THREADS':'2'}, stdout=log,stderr=log)
    def stop():
        if p.poll() is None:p.terminate()
        try:p.wait(5)
        except subprocess.TimeoutExpired:p.kill();p.wait()
    group.callback(stop)
    until=time.monotonic()+12
    while p.poll() is None and time.monotonic() < until:
        if ready.read_text().splitlines()==['ready']*expect:return p
        time.sleep(.01)
    raise RuntimeError((root/(ready.name+'.log')).read_text())


def main(cmd):
    agent_ver = (pathlib.Path(__file__).resolve().parent.parent / 'AGENT_VERSION').read_text().strip()
    ver=subprocess.check_output([*cmd,'--version'],text=True).strip()
    assert ver == f'fwd-core {agent_ver}', ver
    assert subprocess.check_output([*cmd,'--capabilities'],text=True).strip()=='reuse-port-v1'
    print(ver)
    with tempfile.TemporaryDirectory() as td,contextlib.ExitStack() as g:
        root=pathlib.Path(td)
        echo=tcp_server(g)
        udp=udp_server(g)
        aa,bb=tcp_server(g,b'A'),tcp_server(g,b'B')
        p_tcp,p_udp,p_bal,ws1,ws2,tls1,tls2=[get_port() for _ in range(7)]
        assert len({p_tcp,p_udp,p_bal,ws1,ws2,tls1,tls2})==7
        conf=(config(p_tcp,echo)+config(p_udp,udp,'[tunnels.proto]\ndisable_tcp=true\nenable_udp=true')+
              config(p_bal,aa,f'extra_targets=["{bb}"]\nlb_policy="roundrobin: 1, 1"')+
              config(ws1,f'127.0.0.1:{ws2}','outbound_obfs="ws;host=example.test;path=/chat"')+
              config(ws2,echo,'inbound_obfs="ws;host=example.test;path=/chat"')+
              config(tls1,f'127.0.0.1:{tls2}','outbound_obfs="tls;sni=example.test;insecure"')+
              config(tls2,echo,'inbound_obfs="tls;servername=example.test"'))
        first=process(g,root,cmd,p_tcp,conf,7)
        assert exchange(p_tcp)==b'hello'
        assert exchange(p_udp,'udp')==b'hello'
        assert {exchange(p_bal) for _ in range(8)}=={b'Ahello',b'Bhello'}
        assert exchange(ws1)==b'hello' and exchange(tls1)==b'hello'
        second=process(g,root,cmd,p_tcp,conf,7)
        assert first.poll() is None and second.poll() is None
        first.terminate();first.wait(5)
        assert exchange(p_tcp)==b'hello' and exchange(p_udp,'udp')==b'hello'
        print('TCP UDP balance WS TLS and overlapping listeners: OK')


if __name__=='__main__':main(sys.argv[1:])
