# Hệ thống Croc Media

Croc Media trên nhánh `quang_anh` mở rộng luồng phát webcam của nhánh `mquan` thành gọi hai chiều, phát cho một hoặc nhiều người và chat đồng thời. Người gửi chia sẻ mã mời, người nhận nhập mã trong terminal. Video mở trong FFplay. Xem [README](../../README.md#clone-và-build) để clone và build trên Windows hoặc Linux.

## Tạo phiên và tham gia

| Tính năng | Bên tạo | Bên tham gia | Hình, tiếng và chat |
| --- | --- | --- | --- |
| Gọi hai chiều | `croc call` | `croc call --join` | A và B thấy, nghe nhau. Hai bên chat trong terminal. Micro mặc định bật. |
| Phát cho một người | `croc stream` | `croc stream --join` | B xem A. Hai bên chat trong terminal. Người phát có thể dùng `--mic` để gửi tiếng hoặc `--audio-only` để chỉ gửi tiếng. |
| Chat riêng | `croc chat` | `croc chat --join` | Hai bên gửi văn bản trong terminal tương tác. |
| Phát cho nhiều người | `croc stream --broadcast` | `croc stream --broadcast --join` trong LAN | Một người gửi hình và tiếng cho nhiều người. Giao diện phía phát dùng terminal để điều khiển thiết bị và chất lượng. |

Bên tạo gửi riêng mã sáu từ cho người tham gia. Bên nhận dán cả mã tại prompt ẩn rồi nhấn Enter. Khi được hỏi, chọn camera và micro đang dùng. Trong các ví dụ, thay `croc` bằng `.\croc.exe` trên PowerShell hoặc `./croc` trên Linux nếu chạy file vừa build trong thư mục hiện tại.

### Demo trên một máy Windows

Gọi hai chiều với hình và tiếng mẫu để hai tiến trình có thể chạy cùng lúc. Mở hai PowerShell tại thư mục chứa `croc.exe`.

```powershell
# Terminal A
.\croc.exe --local call --listen 127.0.0.1:10011 --test-source

# Terminal B
.\croc.exe --local call --join --connect 127.0.0.1:10011 --test-source
```

Nhập mã của A ở B. Hai cửa sổ FFplay hiện hình mẫu. Gõ tin trong mỗi cửa sổ PowerShell và thử `/quality 720p` trong lúc gọi. Với stream webcam thật trên cùng máy, đổi `call` thành `stream` ở cả hai lệnh và bỏ `--test-source` ở cả hai đầu. Chỉ đầu phát mở webcam. `127.0.0.1` là địa chỉ của máy đang chạy lệnh. Nếu cổng 10011 bận, đổi số cổng ở cả hai lệnh. Chat riêng có thể thử bằng `chat` và `chat --join` ở hai terminal khi relay truy cập được.

### Demo trên hai máy

Dùng các lệnh trong bảng đầu tiên rồi nhập mã ở B. Cùng lệnh dùng được trong LAN và giữa hai mạng Wi-Fi khác nhau. Để thử camera thật, dùng lệnh mặc định. Bản build đã có relay của dự án nên người gọi và người xem có thể bắt đầu mà không cần nhập IP hoặc chạy `relay-config`.

Khi muốn thử riêng LAN và discovery bị chặn, A có thể chạy `croc --local call --listen 0.0.0.0:10011`. B chạy `croc --local call --join --connect IP_LAN_CUA_A:10011`. Cho phép Croc qua firewall của mạng tin cậy trên cả hai máy. Chiều gọi ngược dùng thêm một listener trên máy B.

## Phát cho nhiều người

Trong LAN, A chạy `croc stream --broadcast --viewers 3 --mic --quality 720p`. Mỗi người xem chạy `croc stream --broadcast --join` và nhập cùng mã. Có thể dùng `--connect IP:PORT` khi cần chỉ rõ máy phát. Mặc định có 4 chỗ, cấu hình được từ 2 đến 8 chỗ.

Qua Internet, chủ phòng bật chế độ relay và cấp cho mỗi người một số chỗ khác nhau. Với ba chỗ, dùng `1`, `2`, `3`.

```text
croc stream --broadcast --no-local --viewers 3 --mic
croc stream --broadcast --no-local --join --slot 1
```

Người phát vẫn chia sẻ một mã mời. Croc tạo một phiên mạng với từng chỗ xem vì mỗi phòng TCP relay ghép hai đầu. Chế độ nhóm chỉ phát hình và tiếng. Một capture cung cấp MPEG-TS cho tất cả người xem, còn mỗi kết nối có khóa và hàng đợi riêng. Gói cũ có thể bị bỏ nếu một người xem nhận chậm. Người vào sau nhận luồng hiện tại. Băng thông tải lên tăng theo số người xem vì máy phát gửi từng bản đã mã hóa riêng. Chất lượng là thiết lập chung của người phát.

## Camera, micro và chất lượng

| Lệnh terminal | Tác dụng |
| --- | --- |
| `/camera` hoặc `/cam` | Bật/tắt camera trên máy đang gửi. Khi tắt, FFmpeg nhả camera và gửi hình đen. |
| `/mic` | Bật/tắt micro trên máy đang gửi. Track tiếng đã chọn phát im lặng khi tắt. Với stream, dùng `--mic` từ đầu để có track này. |
| `/quality 480p`, `/quality 720p`, `/quality 1080p` | Đổi chất lượng của đầu đang gửi. Có thể chọn trước bằng `--quality`. |
| `/status`, `/devices` | Kiểm tra cấu hình hiện tại và thiết bị đã chọn. |
| `/help`, `/quit` | Xem lệnh hoặc kết thúc phiên. Người phát nhóm dùng `/quit` để dừng cả buổi. |

| Mức | Độ phân giải | FPS | Trần bitrate video |
| --- | --- | ---: | ---: |
| 480p mặc định | 640 × 480 | 25 | 2 Mbit/s |
| 720p | 1280 × 720 | 30 | 4,5 Mbit/s |
| 1080p | 1920 × 1080 | 30 | 8 Mbit/s |

Đổi thiết lập làm FFmpeg khởi động lại, nên hình có thể ngắt ngắn trong khi phiên chat vẫn hoạt động. Chất lượng thực phụ thuộc camera, CPU và mạng. Nếu thiết bị từ chối chế độ đã chọn, capture có thể thử lại ở 480p. `/status` cho biết cấu hình đang áp dụng. Người xem có thể thấy hình đã nằm trong bộ đệm trong chốc lát sau khi người phát tắt camera hoặc micro.

## FFmpeg, MPEG-TS và đường media

FFmpeg lấy camera và micro qua DirectShow trên Windows. Trên Linux, camera dùng V4L2, micro dùng PulseAudio hoặc lớp tương thích PulseAudio của PipeWire. FFmpeg mã hóa hình H.264 bằng `libx264` và tiếng AAC khi có track âm thanh. MPEG-TS đóng gói dữ liệu đã nén thành các packet 188 byte. Croc đọc qua pipe, gom tối đa sáu packet MPEG-TS mỗi datagram, rồi xác thực và mã hóa từng gói trước khi gửi. Bên nhận giải mã và đưa MPEG-TS qua pipe cho FFplay hiển thị hình và phát tiếng.

```mermaid
flowchart LR
    A[Camera và micro] --> F[FFmpeg: H.264 và AAC trong MPEG-TS]
    F --> E[Croc mã hóa AES-256-GCM]
    E --> D[UDP trực tiếp]
    E --> R[Relay: UDP hoặc TCP]
    D --> B[Croc xác thực và giải mã]
    R --> B
    B --> P[FFplay]
```

MPEG-TS vừa với luồng gói nhỏ và có các điểm đồng bộ để tiếp tục sau gián đoạn. Croc sắp xếp lại UDP trong một cửa sổ ngắn, bỏ qua gói đến quá muộn hoặc thất lạc và tiếp tục ở các packet hoặc keyframe sau. Gói UDP media đã mất không được gửi lại. Việc đổi đường truyền xảy ra khi bước xác nhận hoặc duy trì đường UDP thất bại, chẳng hạn khi đường trực tiếp không còn nhận được media. Một gói thất lạc lẻ không tự kích hoạt chuyển sang TCP.

## LAN, NAT và relay

| Đường dùng | Điều khiển và chat | Hình và tiếng |
| --- | --- | --- |
| Hai máy kết nối trực tiếp trong LAN | TCP trực tiếp giữa hai máy | UDP trực tiếp qua cổng thương lượng |
| Khác LAN, đục lỗ NAT thành công | TCP qua relay của dự án | UDP trực tiếp giữa hai máy |
| Đục lỗ NAT thất bại | TCP qua relay của dự án | UDP qua relay của dự án |
| UDP relay không sử dụng được | TCP qua relay của dự án | Kết nối TCP media qua cùng relay |

1. Với `call` hoặc `stream` 1:1, B dò định danh phòng bằng UDP broadcast IPv4 và loopback trước, sau đó thử multicast tại `239.255.77.77:10010/UDP`. Trong LAN, broadcast chỉ để tìm phòng, còn media gửi trực tiếp đến từng peer. Nếu không tìm được phòng hoặc kiểm tra đường UDP LAN thất bại, bên nhận thử relay đã cấu hình.
2. Hai đầu kết nối TCP ra relay và xác thực bằng PAKE. Để thử đục lỗ NAT, cả hai gửi đăng ký UDP đến relay trên socket dùng cho media. Relay trả địa chỉ IP và cổng UDP mà nó quan sát được của đầu kia. Hai máy gửi probe có xác thực và trao đổi kết quả qua kênh TCP. Nếu cả hai xác nhận được đường UDP trực tiếp, media dùng đường đó và relay tiếp tục giữ kênh điều khiển.
3. Nếu NAT hoặc firewall ngăn kết nối trực tiếp, hai đầu thử UDP qua relay. Server nhìn session ID để ghép đúng hai endpoint. Nếu đường UDP qua relay cũng không dùng được, media chuyển sang TCP qua cùng server. Luồng media TCP và kênh TCP điều khiển là các kết nối riêng.

`chat` độc lập kết nối TCP vào relay đã chọn, kể cả khi hai người dùng cùng Wi-Fi. Broadcast dùng LAN theo mặc định. Chế độ broadcast qua Internet chọn `--no-local` và `--slot` như phần demo nhóm.

### Relay của dự án

Relay đang triển khai trên EC2 `unemployed`, Sydney (`ap-southeast-2`), tại `16.178.131.167:9009`. Dịch vụ `croc-private-relay.service` chạy bản relay của dự án. TCP 9009 nhận kết nối điều khiển, chat và media TCP dự phòng. UDP 9009 nhận đăng ký NAT và chuyển tiếp media. Lệnh relay cũng dùng cổng TCP phụ 9010, hiện cần cho cấu hình khởi động phía server và nằm ngoài ingress công khai của bản triển khai media. `call` và `stream` sử dụng relay được chọn cho phiên, không tự đổi sang relay công cộng của Croc.

```text
croc relay-config
```

Lệnh trên hiển thị relay được lưu hoặc đóng sẵn. Thứ tự ưu tiên là `--relay` hoặc `CROC_RELAY`, cấu hình đã lưu, rồi mặc định của bản build. `croc relay-config --clear` xóa cấu hình lưu để bản build quay về mặc định. Khi IP công khai EC2 thay đổi, cập nhật [media_relay_defaults.go](../cli/media_relay_defaults.go) và build lại. Người vận hành muốn dùng máy chủ khác chạy `croc relay --host 0.0.0.0 --ports 9009,9010` trên máy chủ và cấp cho client một địa chỉ truy cập được. Mật khẩu relay dùng để cho phép kết nối vào máy chủ, độc lập với mã mời.

| Dòng log | Kết luận |
| --- | --- |
| `Streaming via Direct UDP` | Đang gửi UDP trực tiếp trong LAN. |
| `Streaming via direct UDP (NAT hole punching)` | Đang gửi UDP trực tiếp sau khi xác nhận đục lỗ NAT. |
| `Streaming via UDP relay` | Media đang đi UDP qua relay. |
| `Streaming via TCP relay` hoặc `Switched to TCP relay` | Media đang đi TCP qua relay. |

Phía nhận có các dòng `Receiving stream via ...` tương ứng. Dòng `Trying direct UDP NAT hole punching...` chỉ báo đang thử. Để kiểm tra riêng relay, thêm `--no-local` vào lệnh ở hai đầu. Thêm `--no-nat-punch` nếu muốn bỏ bước thử trực tiếp để kiểm tra UDP qua relay trước, rồi TCP fallback khi UDP không dùng được.

## Mã mời, khóa và chat

- **Định danh phòng và bí mật.** Hai từ đầu được băm SHA-256 cùng tên giao thức để tạo định danh rendezvous. Định danh giúp ghép đúng kết nối trước khi hai bên bắt tay. Bốn từ sau là passphrase của SPAKE2. Relay cần định danh phòng để ghép hai đầu, còn hai đầu xử lý passphrase tại máy của mình.
- **SPAKE2 trên P-256.** Chat riêng và luồng media dùng `pakekey` chung của Croc với mục đích phiên riêng. Sau SPAKE2, HKDF-SHA256 và salt ngẫu nhiên 32 byte dẫn xuất vật liệu khóa. Hai bên xác nhận bằng HMAC-SHA256, ràng buộc theo phòng, mục đích, vai trò, đường cong và thông điệp bắt tay.
- **Khóa lưu lượng.** `chat` độc lập dùng hai khóa AES-256-GCM theo hướng và tái sử dụng `crypt.NewAESGCM` của Croc. Mỗi phiên media dùng bốn khóa AES-256-GCM từ HKDF-SHA256, chia theo hai hướng và hai loại dữ liệu điều khiển/media. Việc tách khóa cho phép mỗi chiều và loại kênh quản lý nonce độc lập. Bộ đếm kiểm tra thứ tự bản ghi TCP hoặc hỗ trợ cửa sổ chống phát lại cho UDP.
- **Chat khi đang gọi hoặc stream.** TEXT và ACK là bản tin trong chính kênh TCP điều khiển của phiên media. Chúng dùng cùng khóa điều khiển theo hướng, trong khi hình/tiếng dùng khóa media riêng. `received by peer` cho biết ứng dụng đầu kia đã nhận. Giới hạn nội dung là 1119 byte UTF-8 mỗi tin trong phiên media và 16 KiB mỗi tin cho chat riêng.
- **Chiều video ngược.** Cuộc gọi mở phiên A → B trước. B gửi lời mời nội bộ qua kênh điều khiển đã mã hóa để mở B → A. Chiều ngược có PAKE, salt, khóa và trạng thái truyền riêng. Người dùng chỉ trao đổi mã mời chính, chat giữ trên phiên chính.
- **Relay và quyền riêng tư.** Relay chuyển tiếp dữ liệu đã mã hóa đầu cuối, đồng thời vẫn thấy thông tin định tuyến, IP, kích thước và thời điểm gói. Mã mời cấp quyền xác thực với người ngang hàng, vì vậy hãy gửi riêng cho người tham gia.

## Mã nguồn và kiểm thử

| Phần | Mã nguồn |
| --- | --- |
| CLI, lệnh call và chọn relay | [src/cli](../cli) |
| Tạo và tách mã mời | [src/codephrase](../codephrase) |
| SPAKE2, xác nhận và dẫn xuất khóa | [src/pakekey](../pakekey) |
| Chat độc lập | [src/chat](../chat) và [đặc tả chat](SECURE_CHAT_SPEC.md) |
| Phiên media, NAT, điều khiển và FFmpeg | [src/stream](../stream) và [src/stream/media](../stream/media) |
| UDP relay và rendezvous | [udp_relay.go](../tcp/udp_relay.go) và [udp_rendezvous.go](../tcp/udp_rendezvous.go) |

```powershell
go test ./src/stream ./src/stream/media ./src/chat
python scripts/test-stream-chat.py --binary .\croc.exe --duplex --require-udp
```

Script chạy hai CLI với FFmpeg/FFplay và nguồn mẫu, kiểm tra LAN, UDP relay, chat/ACK và đổi chất lượng. Kiểm thử triển khai đã mở kết nối TCP/UDP đến EC2 qua Internet. Stream và call bằng nguồn mẫu đã chuyển qua UDP relay, chat độc lập đã chạy qua TCP. Lần thử triển khai dùng hai client trên cùng một máy, chưa xác nhận webcam/micro thật hoặc hai máy ở hai Wi-Fi độc lập. Trên Windows, `TestWrongPassword` trong gói TCP quan sát thấy kết nối bị đóng thay cho thông báo `bad password` mà test mong đợi. Phiên bản này chưa có kiểm toán bảo mật độc lập.
