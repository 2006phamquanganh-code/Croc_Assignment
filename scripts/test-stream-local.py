#!/usr/bin/env python3
"""Exercise the real CLI + FFmpeg + ffplay on loopback.

The default uses synthetic media. Explicit --camera/--microphone flags enable
real device capture; --display opens a visible window. Audio output stays muted.

Use --duration 1800 for a 30-minute soak. Invitations stay in process memory
and are redacted from failure output. This does not validate physical devices,
two-machine networking, visible latency, or actual audio output.
"""
import argparse
from pathlib import Path
import os
import queue
import re
import signal
import subprocess
import threading
import time


def launch(args, env):
    proc = subprocess.Popen(args, env=env, stdout=subprocess.PIPE,
                            stderr=subprocess.STDOUT, text=True, bufsize=1)
    lines = queue.Queue()
    history = []

    def read():
        for line in proc.stdout:
            history.append(line.rstrip())
            lines.put(line.rstrip())
        lines.put(None)

    reader = threading.Thread(target=read, daemon=True)
    reader.start()
    return proc, lines, history, reader


def wait_line(proc, lines, pattern, timeout=15):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        try:
            line = lines.get(timeout=max(0.01, end - time.monotonic()))
        except queue.Empty:
            break
        if line is None:
            raise RuntimeError(f"process exited before {pattern!r}: {proc.poll()}")
        match = re.search(pattern, line)
        if match:
            return match
    raise RuntimeError(f"timed out waiting for {pattern!r}")


def process_tree(pid):
    result = {pid}
    pending = [pid]
    while pending:
        parent = pending.pop()
        for path in Path(f"/proc/{parent}/task").glob("*/children"):
            try:
                children = [int(value) for value in path.read_text().split()]
            except (OSError, ValueError):
                continue
            for child in children:
                if child not in result:
                    result.add(child)
                    pending.append(child)
    return result


def rss_kib(pid):
    try:
        text = Path(f"/proc/{pid}/status").read_text()
        match = re.search(r"^VmRSS:\s+(\d+)", text, re.MULTILINE)
        return int(match.group(1)) if match else 0
    except OSError:
        return 0


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", default="/tmp/croc-stream")
    parser.add_argument("--duration", type=float, default=10)
    parser.add_argument("--discover", action="store_true", help="use LAN discovery instead of --connect")
    parser.add_argument("--camera", help="capture this real V4L2 camera")
    parser.add_argument("--microphone", help="capture this real PulseAudio source")
    parser.add_argument("--display", action="store_true", help="show a real playback window")
    args = parser.parse_args()
    if args.duration <= 0 or args.duration > 7000:
        parser.error("duration must be between 0 and 7000 seconds")
    env = os.environ.copy()
    env.pop("CROC_SECRET", None)
    if args.display:
        env.pop("SDL_VIDEODRIVER", None)
    else:
        env["SDL_VIDEODRIVER"] = "dummy"
    env["SDL_AUDIODRIVER"] = "dummy"
    children = []
    invitation = ""
    try:
        source = []
        if args.camera:
            source += ["--camera", args.camera]
        elif args.microphone:
            source += ["--audio-only"]
        else:
            source += ["--test-source", "--mic"]
        if args.microphone:
            source += ["--microphone", args.microphone]
        host = launch([args.binary, "--yes", "stream", *source,
                       "--listen", "0.0.0.0:0" if args.discover else "127.0.0.1:0"], env)
        children.append(host)
        invitation = wait_line(host[0], host[1], r"Stream invitation: (.+)").group(1)
        address = wait_line(host[0], host[1], r"TCP listener: (.+)").group(1)
        viewer_env = dict(env, CROC_SECRET=invitation)
        destination = [] if args.discover else ["--connect", address]
        viewer = launch([args.binary, "--yes", "stream", "--join", *destination], viewer_env)
        children.append(viewer)
        wait_line(host[0], host[1], r"Streaming:")
        wait_line(viewer[0], viewer[1], r"Receiving stream")
        end = time.monotonic() + args.duration
        next_report = time.monotonic() + 30
        known_children = set()
        samples = []
        while time.monotonic() < end:
            for proc, _, _, _ in children:
                if proc.poll() is not None:
                    raise RuntimeError(f"stream ended early: {proc.returncode}")
            tree = set()
            for proc, _, _, _ in children:
                descendants = process_tree(proc.pid)
                tree.update(descendants)
                known_children.update(descendants - {proc.pid})
            samples.append(sum(rss_kib(pid) for pid in tree))
            if time.monotonic() >= next_report:
                elapsed = args.duration - (end - time.monotonic())
                print(f"running {elapsed:.0f}s; process-tree RSS {samples[-1] / 1024:.1f} MiB", flush=True)
                next_report += 30
            time.sleep(min(1, max(0, end - time.monotonic())))
        viewer[0].send_signal(signal.SIGINT)
        for proc, _, _, _ in reversed(children):
            code = proc.wait(timeout=8)
            if code != 0:
                raise RuntimeError(f"unclean shutdown: {code}")
        survivors = [pid for pid in known_children if Path(f"/proc/{pid}").exists()]
        if survivors:
            raise RuntimeError(f"media children survived shutdown: {survivors}")
        print(f"PASS: authenticated CLI media stream stayed alive for {args.duration:g}s; both peers and media children exited cleanly")
        print(f"Process-tree RSS: min={min(samples)/1024:.1f}, max={max(samples)/1024:.1f}, last={samples[-1]/1024:.1f} MiB")
    except BaseException:
        for _, _, history, _ in children:
            for line in history[-25:]:
                if invitation:
                    line = line.replace(invitation, "[redacted invitation]")
                print(line)
        raise
    finally:
        for proc, _, _, _ in children:
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait()
        for _, _, _, reader in children:
            reader.join(timeout=1)


if __name__ == "__main__":
    main()
