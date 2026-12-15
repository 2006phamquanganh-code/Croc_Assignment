# Croc Call — thay đổi và merge mquan

Cập nhật 15/12/2026, nhánh `quang_anh`.

## Mã nguồn Minh Quân đã có gì?

- `78ba1039` có server UDP relay tại `src/tcp/udp_relay.go`, test tại
  `src/tcp/udp_relay_test.go`. Lệnh `croc relay` khởi động TCP và UDP trên cổng
  điều khiển đầu tiên. Đây là code để tự chạy máy chủ, không phải bằng chứng đã
  thuê/triển khai một server Internet riêng.
- Server ghép hai endpoint theo session ID 16 byte, chuyển tiếp datagram mã hóa,
  không giải mã video. Giới hạn session, TTL và loại bỏ địa chỉ thứ ba được giữ.
- `eb627c57` tắt tự chọn relay công cộng cho stream, thêm discovery broadcast,
  giảm bộ đệm âm thanh Windows và bộ đệm phân tích của player, tối ưu mux MPEG-TS.

## Phần kết hợp trên quang_anh

- Merge thực sự nhánh `myrepo/mquan` vào lịch sử Git của `quang_anh`.
- Giữ `stream` một chiều, chat hai chiều trong lúc video chạy.
- Thêm `call` (hoặc `stream --two-way`) để A nhìn/nghe B và ngược lại. Micro mặc
  định bật trong `call`; hai bên dùng thiết bị ở máy mình.
- Người dùng chỉ chia sẻ một mã. Chiều ngược được thiết lập bằng một invitation
  nội bộ mới gửi qua kênh chính đã mã hóa, không hiện hoặc yêu cầu nhập mã thứ hai.
- Tái sử dụng PAKE, AES-GCM và luồng UDP/relay/TCP của mquan cho cả hai chiều.
  Hai phiên media có salt, khóa, bộ đếm và trạng thái transport độc lập.
- Giữ chat/ACK trên kênh điều khiển chính; `/quit`, Ctrl+C hay đóng player kết
  thúc toàn bộ cuộc gọi và thu hồi capture/player.
- Mỗi đầu chọn 480p/720p/1080p độc lập, `/camera`, `/mic`, `/status` ở máy mình.
- Giữ các cải tiến độ trễ của mquan khi giải quyết conflict FFmpeg; giữ cấu hình
  độ phân giải động, mute và clock MPEG-TS qua restart. Encoder giới hạn hai
  thread cho mỗi tiến trình để hai capture HD không tự chiếm toàn bộ CPU; profile
  cũ không chỉ định chất lượng dùng mức 700 kbit/s của mquan.
- Mặc định LAN; khác LAN cần `--relay HOST:PORT`, có thể ép relay bằng `--no-local`.
  Không tự chuyển qua relay public. Mật khẩu relay TCP tách biệt mã PAKE cuộc gọi.

## Kiểm chứng

- Tests stream/media, UDP server và CLI; kiểm tra chat trong lúc media tiếp tục.
- Tests hai chiều qua LAN UDP và relay TCP; thử relay UDP tự chạy bằng hai CLI
  Windows thật, hai FFmpeg và hai ffplay với nguồn mẫu.
- Script `scripts/test-stream-chat.py --duplex --require-udp` yêu cầu cả hai chiều
  thực sự báo `Streaming/Receiving ... UDP relay`, không chấp nhận pass bằng TCP.
- Log tại `tmp/private-udp-duplex.log` xác nhận UDP hai chiều trên relay loopback.
- Kiểm tra giải mã H.264/AAC: A gửi 720p, B gửi 480p. Kiểm tra race và xử lý
  media EOF đến trước STOP có xác thực; EOF đơn thuần không được xem là đóng sạch.
- `go test -race ./src/stream ./src/stream/media` và race riêng `TestUDPRelay`
  đã pass. Chạy toàn bộ TCP suite với race còn lỗi `TestWrongPassword`: trên
  Windows nhận `connection forcibly closed` thay chuỗi `bad password` mà test
  kỳ vọng. Mật khẩu sai vẫn bị từ chối; các file TCP/auth này không đổi so với
  mquan. Chưa sửa bài kiểm thử nền này trong merge.

Kiểm thử nguồn mẫu trên một máy không xác nhận webcam/micro thật, độ trễ cảm
nhận, hay hai máy ở hai mạng độc lập. Chưa triển khai VPS/relay Internet và chưa
có kiểm toán bảo mật độc lập. Hướng dẫn: [demo](CROC_CALL_DEMO.md).
