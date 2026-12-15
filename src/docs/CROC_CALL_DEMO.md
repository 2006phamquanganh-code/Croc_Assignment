# Demo gọi hai chiều, chat và relay UDP riêng

Bản `quang_anh` đã kết hợp code mquan `eb627c57` với gọi hai chiều. Hai đầu
cài cùng bản này, FFmpeg và ffplay. Windows dùng `croc-demo.exe`; Linux dùng
`./croc` với V4L2 và PulseAudio/PipeWire như mquan. Linux mới được cross-build,
chưa thử thiết bị thật. Giao diện chính vẫn là terminal, video mở bằng ffplay.

## Chạy ở đâu?

| Trường hợp | Cách kết nối | Điều kiện |
|---|---|---|
| Cùng máy | Loopback trực tiếp hoặc relay tự chạy trên loopback | Nên dùng nguồn mẫu để không tranh webcam |
| Hai máy cùng LAN | Direct TCP điều khiển + UDP media hai chiều | Hai máy liên lạc được, firewall cho phép ứng dụng |
| Hai máy khác LAN | Qua relay riêng chỉ định rõ | Relay từ code này phải truy cập được từ cả hai mạng |
| Cùng LAN nhưng Wi-Fi chặn máy nhìn nhau | Qua relay truy cập được | Direct/discovery có thể không hoạt động |

Không chỉ định relay thì ứng dụng chỉ tìm LAN, **không tự dùng relay public của
croc**. Chạy code này chưa tạo ra máy chủ Internet: cần developer đặt relay trên
VPS hoặc máy có địa chỉ/cổng truy cập được. Relay chỉ cấu hình một lần; người
dùng cuối vẫn chỉ tạo/nhập mã cuộc gọi. Không cần web, tài khoản hay tunnel.

## 1. Hai máy Windows cùng LAN, không cần relay/Internet

Ví dụ A có IP LAN `192.168.1.10`. Thay bằng IP thực của A (xem bằng `ipconfig`).
Mỗi máy mở PowerShell tại thư mục ứng dụng.

**Máy A:**

```powershell
.\croc-demo.exe --no-update-check --local call --listen 0.0.0.0:10011 --quality 720p
```

**Máy B:**

```powershell
.\croc-demo.exe --no-update-check --local call --join --connect 192.168.1.10:10011 --quality 720p
```

A chọn camera/micro nếu có nhiều thiết bị, copy mã sáu từ và gửi riêng cho B.
B chọn thiết bị của mình, nhập mã ở prompt ẩn rồi Enter. Không hiện ký tự khi
nhập là bình thường. Sau khi xác thực, A thấy/nghe B và B thấy/nghe A. Chat trong
hai terminal trong lúc video vẫn chạy. Mỗi đầu dùng tai nghe để tránh vọng âm.

Chỉ cần `call` và `call --join` nếu discovery hoạt động; các lệnh có IP trên
tránh phụ thuộc multicast/broadcast. Cho phép đúng executable Croc trên mạng
tin cậy trong firewall ở **cả hai máy**, cho TCP/UDP. Chiều ngược dùng listener
TCP và UDP ở cổng thương lượng động trên B; không chỉ có cổng 10011 ở A. Không
tắt toàn bộ firewall. `127.0.0.1` không dùng để kết nối sang máy khác.

## 2. Thử chính relay UDP riêng trên một máy Windows

Mở ba PowerShell trong thư mục executable. Mật khẩu dưới là giá trị demo, cả
ba tiến trình dùng cùng giá trị; khi triển khai hãy chọn mật khẩu riêng.

**R — chạy server relay từ chính code đã build:**

```powershell
.\croc-demo.exe --pass DEMO_RELAY_PASS relay --host 127.0.0.1 --ports 9009,9010
```

**A — gọi với nguồn mẫu:**

```powershell
.\croc-demo.exe --no-update-check --relay 127.0.0.1:9009 --pass DEMO_RELAY_PASS call --no-local --test-source
```

**B — tham gia với nguồn mẫu:**

```powershell
.\croc-demo.exe --no-update-check --relay 127.0.0.1:9009 --pass DEMO_RELAY_PASS call --no-local --join --test-source
```

Copy mã A sang B. Hình màu/âm thanh mẫu là đúng chế độ test. Mật khẩu relay
không phải mã cuộc gọi: mật khẩu để truy cập TCP relay, mã mời để PAKE hai đầu.
Để gọi camera/micro thật, bỏ `--test-source` và dùng hai máy để tránh tranh thiết bị.

Log server phải có `starting UDP stream relay`; log client xác nhận đường media:

```text
Streaming via UDP relay (...)
Receiving stream via UDP relay (...)
```

Mỗi đầu có cả dòng gửi và dòng nhận chiều ngược. Nếu hiện `UDP relay unavailable`
hoặc `... via TCP relay`, media đã dùng TCP. Dòng giới thiệu `prefers UDP` chưa
phải xác nhận UDP thành công. Dù media UDP, điều khiển/chat vẫn dùng TCP mã hóa.

Lệnh relay yêu cầu danh sách ít nhất hai cổng TCP; server UDP của stream chạy
trên số cổng đầu (9009). Với `call` hiện tại, điều khiển, chat và TCP fallback
media dùng 9009; 9010 là cổng TCP bổ trợ của lệnh relay cho các luồng croc khác.

## 3. Hai máy khác LAN qua relay riêng

Developer chạy relay từ bản này trên máy hai bên truy cập được, ví dụ địa chỉ
`RELAY_HOST` (phải thay bằng IP/domain thật):

```powershell
.\croc-demo.exe --pass DEMO_RELAY_PASS relay --host 0.0.0.0 --ports 9009,9010
```

Trên firewall/security group của máy relay, cho phép **TCP 9009 và UDP 9009**
để gọi; mở TCP 9010 khi cần luồng phụ/truyền file. Nếu relay ở sau router NAT,
router cũng cần chuyển tiếp các cổng cần dùng tới đúng máy. Địa chỉ LAN như
`192.168.x.x` không tự truy cập được từ mạng nhà khác. CGNAT có thể khiến port
forwarding không khả thi; khi đó cần relay trên máy có địa chỉ truy cập được.

**Máy A:**

```powershell
.\croc-demo.exe --no-update-check --relay RELAY_HOST:9009 --pass DEMO_RELAY_PASS call --no-local --quality 480p
```

**Máy B:**

```powershell
.\croc-demo.exe --no-update-check --relay RELAY_HOST:9009 --pass DEMO_RELAY_PASS call --no-local --join --quality 480p
```

Gửi/nhập một mã như demo LAN. Hai đầu kết nối ra relay, không cần cấu hình port
forwarding tại router của từng người dùng. Ưu tiên UDP media, không được thì
fallback TCP trên **cùng relay đã chỉ định**, không đổi qua relay công cộng.
Khác LAN được hỗ trợ theo thiết kế, nhưng cần thử trên hai mạng thật; kiểm tra
loopback/relay local không bảo đảm mọi firewall hoặc nhà mạng đều hoạt động.

Muốn thử relay trên hai máy cùng LAN trước khi triển khai Internet, chạy server
trên A với `--host 0.0.0.0`; cả hai client dùng IP LAN của A thay `RELAY_HOST`.

## 4. Điều khiển và sử dụng đơn giản

Ở terminal mỗi người, gõ tin rồi Enter. Lệnh áp dụng cho camera/micro/chất lượng
**của chính người gõ**, không điều khiển thiết bị từ xa:

| Lệnh | Tác dụng |
|---|---|
| `/quality 480p` | 640×480, nhẹ hơn |
| `/quality 720p` | 1280×720 HD |
| `/quality 1080p` | 1920×1080 Full HD nếu thiết bị/CPU/mạng đáp ứng |
| `/camera` | Bật/tắt nguồn camera; tắt gửi khung đen |
| `/mic` | Bật/tắt nguồn micro; tắt gửi im lặng |
| `/status` | Nguồn thật/mẫu, chất lượng yêu cầu và thực đang gửi |
| `/quit` | Kết thúc cả cuộc gọi |

Đổi chất lượng có thể ngắt hình ngắn do restart capture; chat và khóa phiên giữ
nguyên. Hình/tiếng đã buffer có thể tiếp tục ngắn khi tắt thiết bị. Không có tự
điều chỉnh bitrate, AEC khử vọng kiểu FaceTime, ghi hình hay nhiều người.

Menu `Start-Croc-Call.cmd` (Windows) hoặc `sh Start-Croc-Call.sh` (Linux) có hai
lựa chọn tạo/nhập mã, mặc định LAN. Với relay riêng, người cài đặt có thể cấu hình
`CROC_RELAY=HOST:9009`, `CROC_PASS` trong môi trường của launcher; không cần đổi
mã nguồn. Không chia sẻ mật khẩu relay thật trong ảnh chụp hoặc bản demo công khai.

## 5. Luồng và kiểm chứng

Mã mời chung → PAKE kênh chính → chat/control AES-GCM → trao đổi invitation nội
bộ đã mã hóa → PAKE chiều ngược với salt/khóa riêng → hai stream H.264/AAC trong
MPEG-TS, UDP trực tiếp hoặc UDP qua relay riêng, có TCP fallback theo cấu hình.
Invitation nội bộ không hiển thị và không cần người dùng nhập thêm. Xác thực
thất bại không mở capture; relay không có khóa giải mã media/chat.

UDP relay ghép cặp theo session ID và chuyển gói opaque; mật khẩu admission TCP
không thay việc endpoint kiểm tra AEAD của media. Phiên có mã bị lộ vẫn có nguy
cơ giả danh; chưa có kiểm toán độc lập.

Đã kiểm tra hai CLI thật bằng nguồn mẫu trên Windows, direct và relay tự chạy;
script bắt buộc UDP cả hai chiều đã pass, kèm chat/ACK và đổi chất lượng. Xem
`tmp/private-udp-duplex.log`. Chưa thay thế kiểm tra hai webcam thật, máy Linux
thật hoặc hai mạng độc lập. Xem [ghi chú thay đổi](CROC_CALL_CHANGELOG.md).

```powershell
python scripts/test-stream-chat.py --binary .\croc-demo.exe --duplex --require-udp
```
