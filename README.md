# Croc Media

Croc Media là nhánh `quang_anh` của dự án Croc. Hai người chạy lệnh trên máy của mình, chia sẻ một mã mời và dùng terminal để chat hoặc điều khiển cuộc gọi. Khi có video, hình và tiếng của đầu bên kia được phát bằng FFplay.

| Tính năng | Máy A tạo phiên | Máy B tham gia |
| --- | --- | --- |
| Gọi video và âm thanh hai chiều, chat trong lúc gọi | `croc call` | `croc call --join` |
| Phát webcam một chiều, hai người vẫn chat được | `croc stream` | `croc stream --join` |
| Chat riêng trong terminal | `croc chat` | `croc chat --join` |
| Phát cho nhiều người | Ví dụ và cách cấp chỗ xem trong [tài liệu hệ thống](src/docs/CROC_MEDIA.md#phát-cho-nhiều-người) | Cùng một mã mời cho mọi người xem |

## Clone và build

Cả hai máy cài Git và Go theo phiên bản trong [go.mod](go.mod). Với gọi video, cả hai máy cần có `ffmpeg` và `ffplay` trong PATH. Với stream, máy phát cần FFmpeg có encoder `libx264`, máy xem cần FFplay. Chat riêng chỉ cần Croc và terminal tương tác.

**Windows, trong PowerShell**

```powershell
git clone --branch quang_anh https://github.com/2006phamquanganh-code/Croc_Assignment.git
cd Croc_Assignment
go build -o croc.exe .
```

**Linux**

```bash
git clone --branch quang_anh https://github.com/2006phamquanganh-code/Croc_Assignment.git
cd Croc_Assignment
go build -o croc .
```

## Gọi thử trên hai máy

1. Máy A chạy `croc call`, chọn thiết bị nếu được hỏi và gửi riêng mã mời cho B.
2. Máy B chạy `croc call --join`, nhập mã và nhấn Enter. Ô nhập mã ẩn ký tự.
3. Hai người xem video trong cửa sổ FFplay và gõ tin nhắn trong terminal. Gõ `/camera`, `/mic`, `/quality 720p` hoặc `/quit` để điều khiển phiên.

Nếu chạy từ thư mục vừa build, thay `croc` trong các lệnh bằng `.\croc.exe` trên Windows hoặc `./croc` trên Linux. Cùng lệnh dùng được khi hai máy cùng LAN hoặc khác Wi-Fi. `call` và `stream` ưu tiên đường trực tiếp trong LAN, còn bản build có sẵn relay của dự án cho kết nối Internet. `chat` dùng relay này qua TCP.

## Đọc thêm

- [Tài liệu hệ thống Croc Media](src/docs/CROC_MEDIA.md) có demo trên một máy, stream nhiều người, FFmpeg/MPEG-TS, SPAKE2, mã hóa, NAT, relay và cách đọc log.
- [Bảo mật](SECURITY.md), [kiểm thử](src/docs/TESTING.md), [đóng gói](packaging/README.md) và [giấy phép](LICENSE).
- Croc Media phát triển từ [Croc của schollz](https://github.com/schollz/croc). Nhánh này vẫn có lệnh `croc send` để truyền file.
