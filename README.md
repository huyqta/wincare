# WinCare

Công cụ chăm sóc máy tính Windows 10/11 (64-bit), một file `WinCare.exe`, không cần cài đặt.

## Tự build

Cài Go 1.27+, chạy `build.bat`. Sửa icon hoặc phiên bản: đổi trong `winres/` rồi chạy `go-winres make --arch amd64`.

## Cấu trúc

| File | Vai trò |
|---|---|
| `core/walk.go` | Duyệt ổ đĩa song song, tính dung lượng mục dọn |
| `core/tree.go` | Cây dung lượng cho biểu đồ vòng |
| `core/smart.go` | Giải mã S.M.A.R.T. của NVMe và ATA, dựng lệnh đọc |
| `disks.go` | Gửi truy vấn xuống ổ cứng, nối với ký tự ổ |
| `userdelete.go` | Xóa mục tự chọn, thùng rác, thư mục bị cấm |
| `core/guard.go` | Các chốt an toàn: thư mục cấm, nhận diện file đã mất |
| `core/plan.go` | Lập danh sách file sẽ xóa, xóa đúng danh sách đã duyệt |
| `plan.go` | Quy trình duyệt: `makePlan` rồi `approve` |
| `clean.go` | Danh sách hạng mục dọn dẹp |
| `services.go`, `catalog.go` | Dịch vụ Windows và bảng giải thích từng dịch vụ |
| `memory.go`, `procnotes.go`, `core/procs.go` | RAM theo ứng dụng, tab trình duyệt, dịch vụ |
| `dev.go`, `core/dev.go` | Dọn thư mục sinh ra trong dự án, mô hình Ollama |
| `monitor.go`, `core/monitor.go` | Theo dõi nền ở khay hệ thống, lịch sử, quy tắc cảnh báo |
| `gpu.go` | Mức dùng, bộ nhớ, nhiệt độ GPU |
| `devices.go` | Wi-Fi, Bluetooth, ngoại vi, cảm biến, nhật ký sự cố phần cứng |
| `core/dupes.go` | Tìm file trùng lặp |
| `core/pnp.go`, `core/sensors.go` | Gom thiết bị, đọc số liệu LibreHardwareMonitor |
| `startup.go` | Mục khởi động, ứng dụng, thiết lập thừa, PATH |
| `journal.go` | Nhật ký hoàn tác (lưu trong `HKCU/HKLM\SOFTWARE\WinCare`) |
| `hardware.go`, `live.go` | Thông tin phần cứng, số đo trực tiếp |
| `server.go` | API nội bộ |
| `main.go`, `window.go` | Phần lõi giám sát tiến trình cửa sổ WebView2 |
| `ticket.go` | Vé dùng một lần để cửa sổ lấy token |
| `ui/` | Giao diện HTML/CSS/JS |

Thêm một thư mục cần dọn: thêm một mục vào `categories` trong `clean.go`.

Phát triển giao diện: `WinCare.exe -serve 127.0.0.1:8765 -token dev`, mở `http://127.0.0.1:8765/#dev`.

## Khi gặp lỗi

Nhật ký nằm trong `%LOCALAPPDATA%\WinCare`: `wincare.log` (phần lõi), `window.log` (cửa sổ).

## Quy trình duyệt

Mọi thao tác sửa/xóa chỉ có một đường đi:

1. `POST /api/plan`: lập danh sách chính xác, chỉ đọc.
2. Giao diện hiện danh sách; người dùng bỏ chọn mục muốn giữ.
3. `POST /api/approve`: thực thi đúng danh sách đó. Mỗi danh sách dùng một lần, hết hạn sau 30 phút.

Khi thêm tính năng có thay đổi máy, hãy trả về `action` hoặc `fileGroup` để đi qua quy trình này, không tạo API sửa/xóa riêng.

## Nguyên tắc an toàn

- Trang Ổ cứng chỉ gửi lệnh đọc (`core.AtaReads`); có bài kiểm thử chặn việc thêm lệnh khác.
- Không cho chọn xóa thư mục Windows, Program Files, ProgramData, file khởi động. Kiểm tra cả đường dẫn thật phía sau junction.
- File đổi kích thước hoặc ngày sửa sau khi duyệt sẽ bị bỏ qua. File mới xuất hiện không bị đụng tới.
- Không chạy lệnh mà Windows tự chọn file để sửa (`sfc /scannow`, `dism /RestoreHealth`, `/StartComponentCleanup`).

- Không đi theo junction/symlink, không xóa ra ngoài thư mục đã chọn (`os.Root`).
- File tạm phải cũ hơn 24 giờ, tính theo mốc mới hơn giữa ngày tạo và ngày sửa.
- Ghi nhật ký hoàn tác trước khi đổi dịch vụ, mục khởi động, registry, PATH.
- Chỉ cho đổi dịch vụ trong bảng gợi ý và dịch vụ của phần mềm cài thêm.
- API chỉ nghe trên 127.0.0.1, cần token ngẫu nhiên mỗi lần chạy.

## Gỡ bỏ

Xóa file exe, thư mục `%LOCALAPPDATA%\WinCare` và khóa registry `SOFTWARE\WinCare` trong HKCU, HKLM.

## Giấy phép

Copyright (C) 2026 huyqta

WinCare là phần mềm tự do, phát hành theo [GNU Affero General Public License](LICENSE) phiên bản 3 hoặc mới hơn (AGPL-3.0-or-later). Bạn được dùng, sửa và phân phối lại, với điều kiện bản sửa đổi khi phân phối hoặc cho người khác dùng qua mạng cũng phải công bố mã nguồn theo cùng giấy phép.

Phần mềm được cung cấp nguyên trạng, KHÔNG CÓ BẢO HÀNH.
