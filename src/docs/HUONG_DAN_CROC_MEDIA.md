# Croc Media trên nhánh quang_anh

Tài liệu này mô tả kiến trúc, bảo mật, kết nối và cách sử dụng `call`, `stream`, `stream --broadcast` và relay riêng của dự án. Các ví dụ dùng PowerShell trên Windows và giả định đang ở thư mục có `croc-demo.exe`. Trên Linux, đổi tên chương trình trong ví dụ thành `./croc`.

## Các chế độ

| Chế độ | Hình và tiếng | Tin nhắn | Thiết bị được mở |
|---|---|---|---|
| `call` | A và B thấy, nghe nhau như một cuộc gọi video | Hai bên nhắn ngay trong lúc gọi | Camera và micro của cả hai, mặc định bật |
| `stream` | Một người phát, một người xem | Hai bên nhắn trong lúc phát nếu dùng terminal tương tác | Camera của người phát, micro khi bật |
| `stream --broadcast` | Một người phát cho tối đa 8 người xem cùng lúc, mặc định 4 chỗ | Chế độ xem nhóm chỉ truyền hình và tiếng | Camera và micro của người phát theo cấu hình |

`stream --two-way` là cách khác để bật gọi hai chiều. Người xem mở video của đầu bên kia trong cửa sổ FFplay và dùng terminal cho chat hoặc lệnh điều khiển. Chat trong cuộc gọi hoặc stream 1:1 đi theo chính phiên đã xác thực bằng mã mời. Lệnh `chat` của Croc tạo một phiên nhắn tin độc lập.

## Công nghệ và luồng dữ liệu

| Thành phần | Vai trò trong dự án |
|---|---|
| Go | CLI, discovery LAN, quản lý phiên, socket, xác thực, mã hóa, relay và điều khiển FFmpeg/FFplay |
| DirectShow hoặc V4L2 | FFmpeg mở camera trên Windows qua DirectShow, trên Linux qua V4L2 |
| DirectShow hoặc PulseAudio | Đọc micro. Linux có thể dùng PipeWire thông qua dịch vụ tương thích PulseAudio và dùng `pactl` để liệt kê nguồn |
| FFmpeg và libx264 | Lấy camera/micro, mã hóa video H.264 và âm thanh AAC, đóng gói MPEG-TS rồi ghi qua pipe |
| FFplay | Đọc MPEG-TS đã xác thực và giải mã từ pipe, hiển thị hình và phát tiếng |
| TCP | Trao đổi PAKE, chốt cấu hình, READY/START, chat/ACK, heartbeat, STOP và media khi fallback qua relay |
| UDP | Discovery IPv4 trong LAN và truyền media qua các datagram độc lập. Media đi trực tiếp trong LAN hoặc qua relay riêng |

```mermaid
flowchart LR
    Device["Camera và micro"] --> Encode["FFmpeg · H.264 và AAC trong MPEG-TS"]
    Encode --> Host["Croc bên phát · mã hóa riêng cho từng phiên"]
    Host --> Direct["UDP trực tiếp trong LAN"]
    Host --> Relay["Relay riêng · UDP hoặc TCP fallback"]
    Direct --> Viewer["Croc bên xem · xác thực và giải mã"]
    Relay --> Viewer
    Viewer --> Player["FFplay · hình và tiếng"]
```

1. Người tạo gửi riêng mã mời sáu từ. Discovery LAN quảng bá định danh phòng và cổng TCP. Người xem nhập mã tại prompt ẩn.
2. Hai đầu xác thực qua TCP, thương lượng track hình/tiếng và đường truyền. Người xem kiểm tra đường UDP bằng challenge có xác thực rồi báo trình phát sẵn sàng. Người gửi bắt đầu capture sau khi phiên đã xác thực và người xem sẵn sàng.
3. Mỗi gói chứa tối đa sáu packet MPEG-TS, mỗi packet 188 byte. Mỗi gói media được xác thực và mã hóa riêng. Người xem sắp xếp lại UDP trong một cửa sổ ngắn và bỏ qua packet thất lạc. Keyframe định kỳ giúp decoder phục hồi.
4. Với `call`, phiên chính mang chat và stream A → B. B gửi một mã nội bộ qua kênh đã mã hóa để mở stream B → A với PAKE, khóa và session ID riêng. Người dùng chỉ trao đổi mã mời chính.
5. Với `--broadcast`, một tiến trình capture hoạt động tại một thời điểm. Go chia các gói MPEG-TS cho những người xem đã sẵn sàng, rồi mã hóa riêng trên kết nối của mỗi người. Mỗi người có hàng đợi giới hạn. Nếu đường truyền của một người chậm, gói cũ trong hàng đợi của người đó bị bỏ để hạn chế độ trễ. Người đến sau nhận luồng hiện tại, từ lúc họ vào phòng.
6. Người phát đổi chất lượng, camera hoặc micro bằng lệnh terminal. FFmpeg khởi động lại với thiết lập mới và tiếp tục trên phiên mạng cũ. Hình có thể ngắt ngắn. Sau khi người xem đầu tiên kích hoạt capture nhóm, capture tiếp tục chạy cho đến khi người phát dừng buổi hoặc hết giới hạn phiên hai giờ. Việc một người xem rời chỉ đóng phiên của người đó.

## Mã hóa và chat

- **PAKE trên P-256** xác thực dựa vào phần bí mật của mã mời. Hai từ đầu tạo định danh rendezvous bằng SHA-256, bốn từ còn lại làm passphrase của PAKE. Phiên dùng salt ngẫu nhiên 32 byte và xác nhận qua HMAC-SHA256. Transcript ràng buộc phòng, mục đích, đường cong và vai trò.
- **HKDF-SHA256** dẫn xuất khóa, tách kênh điều khiển khỏi media và tách mỗi hướng. **AES-256-GCM** bảo vệ nội dung, đưa header vào dữ liệu xác thực và dùng bộ đếm riêng cho nonce. TCP kiểm tra thứ tự liên tiếp. UDP có cửa sổ chống phát lại. Mỗi người xem broadcast thực hiện PAKE riêng, kể cả khi dùng chung lời mời.
- Chat đi dưới dạng TEXT và ACK trên kênh TCP điều khiển đã mã hóa. Một tin tối đa 1119 byte UTF-8. ACK xác nhận đầu kia đã nhận tin, không phải trạng thái đã đọc. Terminal lọc ký tự điều khiển trong nội dung nhận.
- Relay nhìn thấy thông tin định tuyến như địa chỉ kết nối, kích thước và thời điểm gói. Relay dùng session ID 16 byte để chuyển tiếp datagram UDP, còn hai đầu giữ khóa giải mã. Mật khẩu relay kiểm soát kết nối TCP đến relay. Mã mời dùng để xác thực hai đầu, nên chỉ gửi cho những người được xem.

## LAN, mạng khác nhau và NAT

| Mạng | Đường điều khiển | Đường hình/tiếng | Điều kiện |
|---|---|---|---|
| Cùng LAN | TCP trực tiếp đến người phát | UDP trực tiếp qua cổng động đã thương lượng | Hai máy liên lạc được. Cho phép Croc qua firewall của mạng tin cậy |
| Khác LAN | Mỗi đầu mở TCP đi ra relay riêng | Mỗi đầu gửi probe UDP tới cùng relay. Nếu đường UDP hoạt động, relay chuyển tiếp media hai chiều theo từng phiên | Máy relay phải truy cập được từ cả hai mạng. TCP và UDP trên cổng đầu tiên phải đến được relay để dùng UDP |
| Qua relay, UDP bị chặn | TCP tới relay đã chọn | Fallback sang TCP trên cùng relay | TCP vẫn truy cập được máy relay |

Trong LAN, discovery dùng multicast IPv4 `239.255.77.77:10010/UDP` và gửi thêm probe broadcast hoặc loopback. Có thể bỏ bước dò bằng `--connect IP:PORT`. Cuộc gọi hai chiều cần cả hai máy cho phép kết nối vì chiều ngược có listener TCP riêng trên B. Broadcast LAN dùng unicast riêng cho mỗi người xem.

Ở khác LAN, gói gửi ra tạo ánh xạ NAT từ **mỗi máy tới relay**. Relay trả gói qua ánh xạ đó. Đây là chuyển tiếp qua máy chủ, không phải đục lỗ UDP trực tiếp giữa hai máy. `call` và `stream` hiện không tự dò NAT bằng STUN/ICE, không tự mở cổng router và không tự chọn relay công cộng. Đặt relay tại máy có IP hoặc hostname mà mọi đầu truy cập được. Nếu relay đặt sau NAT, cấu hình chuyển tiếp TCP/UDP đến máy relay hoặc đặt relay ở máy chủ có địa chỉ công khai. Router của mỗi người xem thường chỉ cần cho kết nối đi ra. Dùng IP LAN ở phía client chỉ khi client đó truy cập được IP ấy.

Relay Croc cần ít nhất hai cổng TCP để khởi động lệnh `relay`. Trong ví dụ, cổng đầu 9009 nhận TCP điều khiển, TCP fallback và UDP media. Cổng TCP 9010 là cổng bổ trợ của relay Croc. Với broadcast qua relay, người phát mở một cặp phiên riêng cho từng **chỗ xem**, vì một phòng relay hiện chỉ ghép hai endpoint. Cấp cho mỗi người một số khác nhau, tất cả vẫn dùng cùng một mã mời.

## Chuẩn bị

- Cài cùng bản Croc trên máy phát, máy gọi, máy xem và relay riêng. Kiểm tra `ffmpeg -version` trên máy phát và `ffplay -version` trên máy xem. Với cuộc gọi hai chiều, cả hai máy cần cả hai chương trình.
- Fedora, Debian và các bản phân phối khác có thể đóng gói FFmpeg khác nhau. Bản FFmpeg bên phát cần có encoder `libx264`; hệ điều hành phải cấp quyền dùng camera/micro.
- Nếu build trên máy của mình, dùng `go build -o croc-demo.exe .` trên Windows hoặc `go build -o croc .` trên Linux từ thư mục gốc dự án.
- `--test-source` tạo hình và tiếng mẫu cho máy đang phát. Dùng cờ này ở hai đầu nếu demo hai chiều trên cùng một máy. Khi gọi thật, bỏ cờ này và dùng tai nghe nếu hai thiết bị đặt gần nhau.

## Gọi video và chat giữa hai máy

Nếu hai máy cùng LAN, chạy `call` ở A và `call --join` ở B. Dưới đây là cách chỉ rõ địa chỉ của A khi discovery bị chặn. Thay `192.168.1.10` bằng IPv4 LAN của A.

```powershell
# Máy A
.\croc-demo.exe call --listen 0.0.0.0:10011 --quality 720p

# Máy B
.\croc-demo.exe call --join --connect 192.168.1.10:10011 --quality 720p
```

A gửi mã mời cho B. B dán mã tại prompt, nhấn Enter. Sau khi hai luồng lên, mỗi người có một cửa sổ hình của đầu kia. Gõ tin nhắn và Enter trong terminal. Gõ `/quit` hoặc đóng cửa sổ xem để kết thúc cuộc gọi. Menu `Start-Croc-Call.cmd` trên Windows hoặc `sh Start-Croc-Call.sh` trên Linux cũng có lựa chọn tạo và tham gia cuộc gọi.

## Stream cho một người

```powershell
# Máy A
.\croc-demo.exe stream --mic --quality 720p

# Máy B
.\croc-demo.exe stream --join
```

Người xem chọn phiên nếu được hỏi và nhập mã. Người phát gửi hình và tiếng theo thiết lập, người xem nhận stream và hai bên có thể chat trong terminal. `--audio-only` chỉ gửi micro. `--no-chat` dùng luồng xem 1:1 với các prompt xác nhận.

## Stream cho nhiều người trong LAN

```powershell
# Máy phát cho tối đa ba người xem
.\croc-demo.exe stream --broadcast --viewers 3 --mic --quality 720p --listen 0.0.0.0:10011

# Mỗi máy xem chạy cùng một lệnh và nhập cùng mã mời
.\croc-demo.exe stream --broadcast --join --connect 192.168.1.10:10011
```

Có thể bỏ `--connect` để dùng discovery. Khi demo trên một máy, thêm `--test-source` vào lệnh phát, dùng `127.0.0.1:10011` ở lệnh xem và mở hai terminal xem. Nếu phòng đầy, người mới cần đợi một chỗ trống rồi chạy lại lệnh. Người xem có thể đóng FFplay và vào lại. Người phát gõ `/quit` trong terminal để kết thúc toàn bộ buổi.

## Chạy relay riêng và kết nối khác LAN

Chạy lệnh đầu trên máy chủ relay. Đổi `RELAY_HOST` thành IP hoặc hostname mà máy người dùng truy cập được. `DEMO_PASS` là mật khẩu ví dụ, trong triển khai thực tế hãy cấu hình giá trị riêng ở relay và các client.

```powershell
# Máy chủ relay
.\croc-demo.exe --pass DEMO_PASS relay --host 0.0.0.0 --ports 9009,9010

# Cuộc gọi giữa máy A và B
.\croc-demo.exe --relay RELAY_HOST:9009 --pass DEMO_PASS call --no-local
.\croc-demo.exe --relay RELAY_HOST:9009 --pass DEMO_PASS call --no-local --join

# Stream 1:1 qua relay
.\croc-demo.exe --relay RELAY_HOST:9009 --pass DEMO_PASS stream --no-local --mic
.\croc-demo.exe --relay RELAY_HOST:9009 --pass DEMO_PASS stream --no-local --join

# Một máy phát cho ba người, chia sẻ một mã và số chỗ cho từng người
.\croc-demo.exe --relay RELAY_HOST:9009 --pass DEMO_PASS stream --broadcast --no-local --viewers 3 --mic

# Máy xem thứ nhất
.\croc-demo.exe --relay RELAY_HOST:9009 --pass DEMO_PASS stream --broadcast --no-local --join --slot 1
# Các máy xem còn lại thay 1 bằng 2 và 3
```

Để thử relay trên một máy, đổi `--host` và `RELAY_HOST` thành `127.0.0.1` và dùng nguồn mẫu. Xem `Streaming via UDP relay` hoặc `Receiving stream via UDP relay` để xác nhận media thực sự đi UDP. `UDP relay unavailable` kèm `Streaming via TCP relay` cho biết đã fallback. Dòng relay khởi động UDP chỉ cho biết socket máy chủ đã được mở.

## Điều khiển camera, micro và chất lượng

| Lệnh terminal | Tác dụng |
|---|---|
| `/camera` hoặc `/cam` | Bật/tắt camera của đầu đang gửi. Tắt camera gửi hình đen và giải phóng camera |
| `/mic` | Bật/tắt nguồn micro của đầu đang gửi. Track đã chọn vẫn có tiếng im lặng khi tắt. Dùng `--mic` từ đầu nếu stream muốn có track tiếng |
| `/quality 480p` | 640×480, 25 FPS, CRF 22, maxrate 2 Mbit/s |
| `/quality 720p` | 1280×720, 30 FPS, CRF 20, maxrate 4,5 Mbit/s |
| `/quality 1080p` | 1920×1080, 30 FPS, CRF 19, maxrate 8 Mbit/s |
| `/status`, `/devices` | Xem cài đặt hiện tại, camera/micro đã chọn |
| `/help`, `/quit` | Xem lệnh, kết thúc |

CLI mặc định 480p. Dùng `--quality` để chọn trước khi phát. FFmpeg dùng AAC mono 48 kHz ở 64 kbit/s khi có track tiếng. Maxrate là trần encoder, băng thông thực có thể thay đổi. Nếu camera không hỗ trợ chế độ được yêu cầu, capture có thể thử lại ở 480p với định dạng gốc của camera. Người phát broadcast chỉnh chất lượng chung cho mọi người xem. Đường upload xấp xỉ bitrate thực nhân với số người xem, cộng overhead, vì mỗi người nhận một bản mã hóa riêng. Hệ thống chưa tự điều chỉnh bitrate trên từng kết nối.
