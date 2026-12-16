LawOps - terminal SSH cho Windows (bản portable)
====================================================

Không cần cài đặt: mở thư mục này và chạy.

  - Máy Windows 10/11 thông thường (Intel/AMD): mở LawOps.exe
  - Máy Windows chạy chip ARM (ví dụ Snapdragon): mở ARM64\LawOps.exe
    (Windows 11 trên ARM cũng chạy được LawOps.exe nhờ giả lập, nhưng
    chậm hơn; Windows 10 trên ARM thì chỉ chạy được bản ARM64.)

Có thể chép nguyên thư mục này sang USB hoặc máy khác rồi chạy luôn. Muốn
có lối tắt trong menu Start và gỡ cài đặt trong Settings > Apps thì dùng
bộ cài trong thư mục LawOps-Setup đi kèm.

Yêu cầu
  - Windows 10 hoặc 11, 64-bit.
  - Microsoft Edge WebView2 Runtime: có sẵn trên Windows 11 và Windows 10
    bản cập nhật. Nếu máy thiếu, LawOps sẽ đề nghị tải về (cần Internet).

Dữ liệu
  - Danh sách server và các host key đã xác nhận được lưu trong
    %AppData%\lawops. Xoá thư mục chương trình không xoá dữ liệu này.
  - Mật khẩu không bao giờ được lưu.

Cập nhật
  - LawOps tự hỏi khi có bản mới trên GitHub (bấm số phiên bản ở góc trên
    thanh bên trái để kiểm tra ngay). Bản portable không tự cài được: tải
    LawOps-<phiên bản>-portable.zip ở trang mở ra, giải nén đè lên thư mục
    này (đóng LawOps trước). Dữ liệu giữ nguyên.
    https://github.com/lawless0910/LawOps/releases/latest

Cảnh báo SmartScreen
  - LawOps chưa được ký số, nên lần đầu chạy Windows có thể hiện
    "Windows protected your PC". Chỉ bấm "More info" rồi "Run anyway" nếu
    file lấy từ nguồn bạn tin tưởng. So mã SHA256 của file với danh sách
    SHA256SUMS đi kèm bản phát hành:
        Get-FileHash LawOps.exe -Algorithm SHA256

Mã nguồn: https://github.com/lawless0910/LawOps
Giấy phép của các thư viện bên thứ ba: THIRD_PARTY_NOTICES.txt
