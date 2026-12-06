package stream

// Protocol v1 notes
//
// Discovery: IPv4 multicast 239.255.77.77:10010, TTL 1. A 56-byte query is
// {'C','S',1,0}, a 16-byte random query token, then zeros. Unicast responses
// use type 1, echo the token, and carry a 32-byte room ID, uint16 TCP port,
// and two zero reserved bytes. Responses are hints, never authentication.
// Both discovery and receive queues are bounded. Direct IPv4:port is also
// supported when multicast is unavailable (e.g. wireless client isolation).
//
// Authentication: direct IPv4 TCP, croc comm framing, fixed stream-v1 marker,
// P256 PAKE through pakekey (peer-stream-v1, croc-stream-v1 invitation rooms).
// The viewer is role A, publisher B. Exchange A's PAKE value, B's random
// 32-byte salt + PAKE value, confirmation A, confirmation B. The existing
// pakekey transcript binds purpose, room, curve, roles, salt and PAKE values.
// Limit handshake frames to 8192 bytes and each exchange to ten seconds.
// At most eight failed attempts are admitted per single-use host invitation.
//
// Key schedule: HKDF-SHA256 from confirmed pakekey.EncryptionKey with the
// handshake salt. Labels start croc/stream/v1/ and end control/host-to-viewer,
// control/viewer-to-host, udp/host-to-viewer, udp/viewer-to-host. A separate
// session-id label derives a 16-byte session identifier. Each traffic key
// is 32 bytes (AES-256-GCM). No key is shared with chat/file/SSH traffic.
//
// Records: version uint8, kind uint8, session ID [16]byte, sequence uint64 BE,
// ciphertext, 16-byte GCM tag. Entire 26-byte header is AAD. Nonce is four
// zero bytes followed by sequence uint64 BE; counters start at 1 under each
// fresh directional key. Stop before exceeding 2^24 packets or two hours.
// Payload max 1128, whole UDP payload max 1170 bytes. Reject truncated,
// oversized, wrong-session, forged and replayed packets. The UDP receive
// window is 256 packets, advanced only after successful AEAD authentication.
// TCP control records instead require consecutive sequence numbers.
//
// Control: OFFER(video byte, audio byte, UDP port uint16 BE, challenge[32]);
// ACCEPT(UDP port uint16 BE); READY(); START(); PING(); PONG(); STOP();
// STATS(received packet count uint64 BE). Types are 1..8 in that order.
// Flags are 0/1 and at least one track must be present. V1 implies H.264
// 640x480/25fps, 1 Mbit/s and/or AAC 48kHz mono 64 kbit/s in MPEG-TS.
// No remote-provided device names, process arguments or media URLs are run.
//
// UDP endpoints use the authenticated TCP peer IP and negotiated port.
// Viewer sends PROBE(host challenge[32] || viewer challenge[32]); host echoes
// it in PROBE_REPLY. Repeated probes/replies reuse exactly the same sealed
// packet. READY on authenticated TCP acknowledges path verification and local
// player readiness. Host confirms capture locally before START. Each media
// packet contains 1..6 whole 188-byte TS packets. Reorder for at most 60 ms,
// retain at most 128 packets and enqueue at most 32 for playback. Missing
// packets are skipped, never individually ACKed/retransmitted. Periodic IDRs
// let the decoder recover; persistent loss may still corrupt audio/video.
//
// Lifecycle: heartbeat every five seconds, control read timeout 30 seconds,
// media inactivity timeout ten seconds, bounded writes and startup. End of
// either child process, authenticated STOP, control failure or cancellation
// closes both network channels and cancels/reaps local media processes.
// FFmpeg and ffplay exchange plaintext MPEG-TS with croc through private
// pipes. Only encrypted media is sent to network sockets. No relay changes,
// NAT traversal, WebRTC, reconnection or quality selection are in v1.
