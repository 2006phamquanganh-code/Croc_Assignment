# Croc Media

Croc Media là nhánh `quang_anh` của dự án Croc. Người phát gửi hình webcam và âm thanh cho người xem bằng mã mời. Hai bên có thể chat ngay trong terminal đang chạy stream hoặc mở một phiên chat riêng. Người xem dùng FFplay để phát hình và tiếng.

| Tính năng | Máy A tạo phiên | Máy B tham gia |
| --- | --- | --- |
| Phát webcam một chiều, hai người vẫn chat được | `croc stream` | `croc stream --join` |
| Chat riêng trong terminal | `croc chat` | `croc chat --join` |
| Phát cho nhiều người | Ví dụ và cách cấp chỗ xem trong [tài liệu hệ thống](src/docs/CROC_MEDIA.md#phát-cho-nhiều-người) | Cùng một mã mời cho mọi người xem |

## Clone và build

Cả hai máy cài Git và Go theo phiên bản trong [go.mod](go.mod). Máy phát cần FFmpeg có encoder `libx264`, máy xem cần FFplay. Đặt chương trình tương ứng trong PATH. Chat riêng chỉ cần Croc và terminal tương tác.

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

## Phát webcam thử trên hai máy

1. Máy A chạy `croc stream`, chọn thiết bị nếu được hỏi và gửi riêng `Stream invitation` cho B. Thêm `--mic --quality 720p` nếu muốn bật micro và phát HD ngay từ đầu.
2. Máy B chạy `croc stream --join`, nhập mã và nhấn Enter. Ô nhập mã ẩn ký tự.
3. B xem video trong FFplay. Cả hai gõ tin nhắn trong terminal. A có thể dùng `/camera`, `/mic` và `/quality 720p`. Gõ `/quit` để kết thúc.

Nếu chạy từ thư mục vừa build, thay `croc` bằng `.\croc.exe` trên Windows hoặc `./croc` trên Linux. Cùng lệnh dùng được khi hai máy cùng LAN hoặc khác Wi-Fi. `stream` ưu tiên LAN, sau đó dùng relay dự án đã có sẵn trong bản build. `chat` dùng relay này qua TCP.

Nếu `croc stream` hiện `looking for sender...` hoặc `Enter receive code`, chạy `Get-Command croc -All` trong PowerShell để xem file đang được chọn. Nếu đường dẫn trỏ tới Scoop hay WinGet, chạy `.\croc.exe stream` từ thư mục dự án để dùng đúng bản vừa build.

## Đọc thêm

- [Tài liệu hệ thống Croc Media](src/docs/CROC_MEDIA.md) có demo trên một máy, stream nhiều người, FFmpeg/MPEG-TS, SPAKE2, mã hóa, NAT, relay và cách đọc log.
- [Bảo mật](SECURITY.md), [kiểm thử](src/docs/TESTING.md), [đóng gói](packaging/README.md) và [giấy phép](LICENSE).
- Croc Media phát triển từ [Croc của schollz](https://github.com/schollz/croc). Nhánh này vẫn có lệnh `croc send` để truyền file.
