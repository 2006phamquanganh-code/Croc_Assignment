"""Two real CLIs: one-way video plus concurrent duplex chat and live quality.

Uses synthetic media and SDL dummy drivers; opens no camera or microphone.
Invitations are carried in process memory/environment and redacted in logs.
"""
import argparse
import os
from pathlib import Path
import queue
import re
import socket
import subprocess
import threading
import time


def launch(args, env):
    proc = subprocess.Popen(args, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                            stderr=subprocess.STDOUT, text=True, encoding="utf-8", errors="replace", env=env)
    lines, history = queue.Queue(), []

    def read():
        for line in proc.stdout:
            history.append(re.sub(r"Stream invitation: \S+", "Stream invitation: [redacted]", line.rstrip()))
            lines.put(line.rstrip())
        lines.put(None)

    threading.Thread(target=read, daemon=True).start()
    return proc, lines, history


def wait(child, pattern, timeout=25):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            line = child[1].get(timeout=max(.05, deadline-time.monotonic()))
        except queue.Empty:
            break
        if line is None:
            break
        match = re.search(pattern, line)
        if match:
            return match
    raise RuntimeError(f"Missing {pattern}; exit={child[0].poll()}; tail={child[2][-12:]}")


def send(child, text):
    child[0].stdin.write(text + "\n")
    child[0].stdin.flush()


def free_port():
    with socket.socket() as reserve:
        reserve.bind(("127.0.0.1", 0))
        return reserve.getsockname()[1]


def exercise(binary, relay_mode, duplex=False, require_udp=False, require_punch=False):
    env = os.environ.copy()
    for name in ["CROC_SECRET", "CROC_RELAY", "CROC_PASS"]:
        env.pop(name, None)
    env.update(SDL_VIDEODRIVER="dummy", SDL_AUDIODRIVER="dummy")
    base = [str(binary), "--no-update-check", "--yes"]
    children = []
    transport_peers = []
    try:
        if relay_mode:
            port, extra = free_port(), free_port()
            relay = launch(base + ["--pass", "stream-chat-test", "relay", "--host", "127.0.0.1", "--ports", f"{port},{extra}"], env)
            children.append(relay)
            deadline = time.monotonic()+10
            while True:
                try:
                    with socket.create_connection(("127.0.0.1", port), timeout=.2):
                        break
                except OSError:
                    if time.monotonic() > deadline:
                        raise RuntimeError("relay did not start")
                    time.sleep(.1)
            base += ["--relay", f"127.0.0.1:{port}", "--pass", "stream-chat-test"]
        else:
            base += ["--local"]
        relay_flags = ["--no-local"]
        if relay_mode and require_udp:
            relay_flags.append("--no-nat-punch")
        # With a loopback-only listener the invite has no LAN advertisement.
        # This exercises automatic relay rendezvous after an empty LAN search.
        mode = relay_flags if relay_mode and not require_punch else ["--listen", "127.0.0.1:0"]
        command = "call" if duplex else "stream"
        initial_quality = "720p"
        host = launch(base + [command, "--stdio", "--test-source", "--mic", "--quality", initial_quality] + mode, env)
        children.append(host)
        transport_peers.append(("A", host))
        invitation = wait(host, r"Stream invitation: ([a-z-]+)")[1]
        if relay_mode:
            destination = [] if require_punch else relay_flags
        else:
            destination = ["--connect", wait(host, r"TCP listener: (127\.0\.0\.1:\d+)")[1]]
        local_capture = ["--test-source", "--quality", initial_quality] if duplex else []
        viewer = launch(base + [command, "--join", "--stdio"] + local_capture + destination, dict(env, CROC_SECRET=invitation))
        children.append(viewer)
        transport_peers.append(("B", viewer))
        wait(host, "Stream bao mat da ket noi")
        wait(viewer, "Stream bao mat da ket noi")
        send(host, "Xin chào người xem 🎥")
        wait(viewer, "Peer: Xin chào người xem 🎥")
        wait(host, "received by peer")
        send(viewer, "Video vẫn chạy trong lúc chat 👋")
        wait(host, "Peer: Video vẫn chạy trong lúc chat 👋")
        wait(viewer, "received by peer")
        for quality in ["480p", "1080p", "720p"]:
            send(host, "/quality " + quality)
            wait(host, "Dang ap dung: .*Chat luong: " + quality)
            time.sleep(2)
            send(viewer, "Chat sau khi doi " + quality)
            wait(host, "Peer: Chat sau khi doi " + quality)
            wait(viewer, "received by peer")
        time.sleep(3)
        if duplex:
            send(viewer, "/quality 480p")
            wait(viewer, "Dang ap dung: .*Chat luong: 480p")
            time.sleep(2)
            send(host, "A van nhin B va chat sau khi B doi chat luong")
            wait(viewer, "Peer: A van nhin B va chat sau khi B doi chat luong")
            wait(host, "received by peer")
            if os.name == "nt":
                query = f"Get-CimInstance Win32_Process -Filter 'ParentProcessId={host[0].pid} OR ParentProcessId={viewer[0].pid}' | Select-Object -ExpandProperty Name"
                workers = subprocess.run(["powershell.exe", "-NoProfile", "-Command", query], capture_output=True, text=True, check=True).stdout.lower().split()
                if workers.count("ffmpeg.exe") != 2 or workers.count("ffplay.exe") != 2:
                    raise RuntimeError(f"Expected two captures and two players: {workers}")
        if host[0].poll() is not None or viewer[0].poll() is not None:
            raise RuntimeError(f"stream exited early: {host[2][-10:]} {viewer[2][-10:]}")
        send(host, "/quit")
        for child in [host, viewer]:
            if child[0].wait(timeout=10) != 0:
                raise RuntimeError(f"unclean shutdown: {child[2][-12:]}")
        if relay_mode and (require_udp or require_punch):
            for tag, child in transport_peers:
                history = "\n".join(child[2])
                if "UDP relay unavailable" in history or "Streaming via TCP relay" in history or "Receiving stream via TCP relay" in history:
                    raise RuntimeError(f"{tag} unexpectedly fell back to TCP")
                transport = "direct UDP (NAT hole punching)" if require_punch else "UDP relay"
                required = [f"Streaming via {transport}", f"Receiving stream via {transport}"] if duplex else [f"Streaming via {transport}" if tag == "A" else f"Receiving stream via {transport}"]
                if not all(pattern in history for pattern in required):
                    raise RuntimeError(f"{tag} did not confirm {transport}")
        print(f"PASS {'duplex' if duplex else 'one-way'} {'private relay rendezvous' if relay_mode else 'LAN'}: real FFmpeg/ffplay, concurrent Unicode chat/ACK, quality controls, continued chat and graceful close.", flush=True)
    finally:
        if relay_mode:
            for tag, child in transport_peers:
                for line in child[2]:
                    clean = re.sub(r"\x1b\[[0-?]*[ -/]*[@-~]", "", line).strip()
                    if re.search(r"Mode: Relay|Connecting to relay|NAT hole punching|UDP relay unavailable|Streaming via (UDP|TCP) relay|Receiving stream via (UDP|TCP) relay|Switched to TCP relay", clean):
                        print(f"TRANSPORT {tag}: {clean}", flush=True)
        for child in reversed(children):
            if child[0].poll() is None:
                try:
                    send(child, "/quit")
                    child[0].wait(timeout=5)
                    continue
                except (OSError, subprocess.TimeoutExpired):
                    pass
                child[0].terminate()
                try:
                    child[0].wait(timeout=5)
                except subprocess.TimeoutExpired:
                    child[0].kill()
                    child[0].wait()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--duplex", action="store_true")
    transport = parser.add_mutually_exclusive_group()
    transport.add_argument("--require-udp", action="store_true", help="require UDP through the private relay")
    transport.add_argument("--require-punch", action="store_true", help="require direct UDP after private relay rendezvous")
    args = parser.parse_args()
    for relay_mode in [False, True]:
        exercise(args.binary.resolve(), relay_mode, args.duplex, args.require_udp, args.require_punch)
