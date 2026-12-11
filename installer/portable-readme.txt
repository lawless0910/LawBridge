LawBridge - terminal SSH cho Windows (bản portable)
====================================================

Không cần cài đặt: mở thư mục này và chạy.

  - Máy Windows 10/11 thông thường (Intel/AMD): mở LawBridge.exe
  - Máy Windows chạy chip ARM (ví dụ Snapdragon): mở ARM64\LawBridge.exe
    (Windows 11 trên ARM cũng chạy được LawBridge.exe nhờ giả lập, nhưng
    chậm hơn; Windows 10 trên ARM thì chỉ chạy được bản ARM64.)

Có thể chép nguyên thư mục này sang USB hoặc máy khác rồi chạy luôn. Muốn
có lối tắt trong menu Start và gỡ cài đặt trong Settings > Apps thì dùng
bộ cài LawBridge-Setup-<phiên bản>.exe đi kèm.

Yêu cầu
  - Windows 10 hoặc 11, 64-bit.
  - Microsoft Edge WebView2 Runtime: có sẵn trên Windows 11 và Windows 10
    bản cập nhật. Nếu máy thiếu, LawBridge sẽ đề nghị tải về (cần Internet).

Dữ liệu
  - Danh sách server và các host key đã xác nhận được lưu trong
    %AppData%\lawbridge. Xoá thư mục chương trình không xoá dữ liệu này.
  - Mật khẩu không bao giờ được lưu.

Cảnh báo SmartScreen
  - LawBridge chưa được ký số, nên lần đầu chạy Windows có thể hiện
    "Windows protected your PC". Chỉ bấm "More info" rồi "Run anyway" nếu
    file lấy từ nguồn bạn tin tưởng. So mã SHA256 của file với danh sách
    SHA256SUMS đi kèm bản phát hành:
        Get-FileHash LawBridge.exe -Algorithm SHA256

Mã nguồn: https://github.com/lawless0910/LawBridge
Giấy phép của các thư viện bên thứ ba: THIRD_PARTY_NOTICES.txt
