# Stream mquan: chat đồng thời video và chọn chất lượng

Cập nhật 15/12/2026, nhánh `quang_anh`, nền commit `78ba1039` của `mquan`.
Đã merge tiếp `eb627c57`: mặc định LAN, chỉ dùng relay khi chỉ định địa chỉ.
Tài liệu này mô tả lệnh `stream` một chiều. Gọi **hai chiều** dùng lệnh `call`,
xem [demo LAN và relay riêng](CROC_CALL_DEMO.md).
Bản thử nghiệm gọi hai chiều trước được lưu ở nhánh
`backup/quang_anh-native-call-20261215`; không nằm trong bản này.

## Phạm vi và thay đổi

- Giữ video/âm thanh **một chiều A → B** của `mquan`: B nhìn/nghe A, A chưa
  nhìn/nghe B. Đây chưa phải FaceTime hai chiều.
- Thêm chat **hai chiều A ↔ B trong lúc video đang chạy**, ngay ở hai terminal.
- Dùng chung mã mời sáu từ, PAKE và kênh điều khiển TCP đã mã hóa của stream.
  Không tạo mã chat riêng, không chạy thêm lệnh `croc chat`, không dùng website.
- Giữ nguyên discovery LAN, media UDP, relay UDP và fallback TCP của `mquan`.
- Thêm `--quality` trước khi gửi và `/quality` trong lúc stream có chat.
- Mức 480p mặc định; 720p HD và 1080p Full HD là tùy chọn. Không tự tăng độ nét
  thật của camera thấp cấp hoặc tự thích nghi với đường truyền.
- Chỉnh chất lượng dừng capture cũ rồi khởi động encoder mới. Video có thể
  ngắt ngắn; chat, mã mời, khóa và bộ đếm mã hóa của phiên không đổi.

## Luồng và bảo mật

1. A chạy `stream`, chọn camera/micro rồi gửi riêng mã mời cho B.
2. B chạy `stream --join`, tìm A qua LAN hoặc relay và nhập mã tại prompt ẩn.
3. PAKE P256 và xác nhận khóa của stream mquan xác thực hai đầu; không gửi toàn
   bộ mã hoặc bí mật PAKE cho relay. Media chỉ bắt đầu sau xác thực và READY.
4. FFmpeg lấy camera/micro, mã hóa H.264/AAC, đóng gói MPEG-TS; croc mã hóa media
   qua AES-256-GCM rồi chuyển UDP hoặc relay. FFplay ở B phát video/âm thanh.
5. Cùng lúc đó, TEXT/ACK đi hai chiều trên kết nối điều khiển TCP với khóa riêng
   từng chiều, khác khóa media. TEXT/ACK dùng chung bộ đếm với control, được
   tuần tự hóa bằng mutex; không thay giao thức PAKE hoặc tạo mật khẩu riêng.
6. Bấm vào terminal để gõ chat; bấm vào cửa sổ video chỉ để xem. `/quit`, Ctrl+C,
   đóng player hoặc lỗi kết nối sẽ kết thúc cả video lẫn chat.

Chat tối đa **1119 byte UTF-8 mỗi tin** để giữ giới hạn gói v1 của mquan; chữ có
dấu/emoji có thể chiếm nhiều byte. Tối đa 32 tin đang chờ, 128 sự kiện UI.
`received by peer` xác nhận ứng dụng đã nhận, không xác nhận người đọc. Sau 30
giây chưa ACK hoặc khi mất kết nối, trạng thái có thể là uncertain; không tự gửi
lại. Tin nhận được lọc ký tự điều khiển terminal, không được thực thi thành lệnh.

Hai máy cần cùng bản có chat. Muốn làm việc với stream cũ, dùng `--no-chat` ở
cả hai đầu. Chế độ chat mặc định trong terminal tương tác; tự động hóa bằng pipe
phải dùng cờ nội bộ `--stdio`. Chế độ chat bắt đầu capture/player sau xác thực
mà không hỏi thêm prompt giữa lúc đang gõ tin. `--no-chat` giữ xác nhận kiểu cũ.

Relay vẫn thấy metadata và có thể ngắt dịch vụ. Mã lộ có thể dẫn tới giả danh;
gửi mã riêng. Tính năng chưa có kiểm toán bảo mật độc lập.

## Chất lượng và lệnh

| Mức | Đầu ra | FPS | Video maxrate |
|---|---|---:|---:|
| 480p mặc định | 640 × 480 | 25 | 2 Mbit/s |
| 720p | 1280 × 720 | 30 | 4,5 Mbit/s |
| 1080p | 1920 × 1080 | 30 | 8 Mbit/s |

Maxrate là trần của encoder, không phải băng thông cố định. Cần thêm overhead
MPEG-TS, mã hóa và âm thanh. Nếu camera báo không đặt được chế độ, có một lần
thử lại định dạng camera mặc định và đầu ra 480p; `/status` ghi mức thực đang gửi.

Người gửi chọn `--quality 720p` khi chạy lệnh, hoặc gõ trong lúc video chạy:

```text
/quality 480p
/quality 720p
/quality 1080p
/status
```

Người xem chat bình thường; không điều khiển camera/chất lượng của A từ xa.
`/help`, `/clear`, `/quit` dùng ở cả hai đầu. Bộ điều khiển capture cũng hỗ trợ
`/camera` và `/mic` ở A nếu track đó đã được bật từ đầu; tắt camera gửi khung đen,
tắt micro gửi im lặng. Hình/tiếng đã nằm trong buffer có thể còn phát ngắn.

## Demo trên một máy Windows

Đã build executable tại `croc-demo.exe`. Cài FFmpeg/ffplay trước, mở hai PowerShell.

**A — gửi webcam thật:**

```powershell
cd C:\Users\admin\Documents\GitHub\croc
.\croc-demo.exe --no-update-check --local stream --mic --quality 720p --listen 127.0.0.1:10011
```

Chọn camera/micro nếu được hỏi, copy `Stream invitation`.

**B — xem và chat:**

```powershell
cd C:\Users\admin\Documents\GitHub\croc
.\croc-demo.exe --no-update-check --local stream --join --connect 127.0.0.1:10011
```

Nhập mã A. Chỉ A mở webcam/micro, B không chiếm cùng webcam. Cửa sổ ffplay của B
hiện hình A; hai cửa sổ PowerShell đều gửi/nhận chat trong lúc video chạy.
Gõ `/quality 1080p` ở A rồi chat tiếp; `/quit` kết thúc. Dùng tai nghe để tránh
vọng tiếng. Nếu cổng bận, đóng phiên trước hoặc đổi `10011` ở cả hai lệnh.

Muốn kiểm tra không mở thiết bị, thêm `--test-source` vào lệnh A. Hình màu và
tiếng mẫu là đúng chế độ này, không phải webcam. B vẫn dùng lệnh join trên.

## Hai máy LAN hoặc khác LAN

LAN không Internet: A dùng `--local stream --listen 0.0.0.0:10011`; B dùng
`--local stream --join --connect IP_LAN_CUA_A:10011`. Thêm `--mic --quality 720p`
ở A nếu muốn. Vẫn gửi/nhập cùng mã. Cần mạng cho phép TCP điều khiển và UDP media
trên cổng thương lượng; không tắt toàn bộ firewall. Có thể bỏ IP và dùng discovery
LAN theo cơ chế mquan nếu multicast không bị chặn.

Khác LAN: chạy relay từ bản code này trên máy chủ hai đầu truy cập được. A dùng
`croc-demo.exe --relay HOST:9009 stream --no-local --mic --quality 480p`, B dùng
`croc-demo.exe --relay HOST:9009 stream --no-local --join`; cả hai thêm cùng
`--pass` nếu relay dùng mật khẩu riêng. Gửi/nhập mã như cũ. Relay ưu tiên UDP
rồi chuyển TCP nếu cần; không tự chọn relay công cộng. Xem hướng dẫn relay riêng
trong tài liệu demo gọi hai chiều. Không cần ngrok/cloudflared.

Linux dùng `./croc` thay `croc-demo.exe`, V4L2 cho camera và PulseAudio/PipeWire
cho micro như mquan. Mã được cross-build; chưa thử thiết bị thật trên Linux.

## Kiểm chứng

- Tests chat/ACK Unicode hai chiều đồng thời media tiếp tục, direct UDP và relay
  TCP; kiểm tra giới hạn, dữ liệu lỗi, hủy chờ, stream/media cũ và race detector.
- Hai CLI Windows thật với FFmpeg/ffplay, nguồn mẫu, direct/local relay; chat
  khi video đang chạy, đổi 480p/1080p/720p rồi chat tiếp, kết thúc sạch.
- Các kiểm thử FFmpeg nguồn mẫu không thay thế kiểm tra webcam/micro thật,
  độ trễ cảm nhận, chất lượng thực sau chuyển mức hoặc hai mạng độc lập.

Lệnh developer:

```bash
go test ./src/stream ./src/stream/media
go test -race ./src/stream ./src/stream/media
CROC_STREAM_MEDIA_TEST=1 go test ./src/stream ./src/stream/media -count=1
python scripts/test-stream-chat.py --binary ./croc-demo.exe
```
