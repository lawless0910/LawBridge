# LawOps: cơ chế hoạt động

Tài liệu này mô tả LawOps làm gì, từng bước, trên máy Windows và trên server Linux mà nó SSH vào: kết nối, terminal, trình duyệt file, từng công cụ, tính năng Internet cho server, cập nhật và cài đặt. Mỗi phần ghi rõ lệnh nào chạy trên server, bằng quyền gì, file nào bị đọc hay sửa, và các lớp bảo vệ trong code.

Viết theo code ở phiên bản v0.1.4 (commit `2fb5b75`). Khi code đổi, tài liệu này cần cập nhật theo. Đường dẫn trong ngoặc trỏ tới file nguồn để đối chiếu; số dòng có thể lệch đi một chút khi code được sửa.

Sơ đồ viết bằng Mermaid: xem đẹp nhất trên GitHub hoặc trong VS Code (bản xem trước Markdown có hỗ trợ Mermaid).

## Mục lục

1. [Tổng quan](#1-tổng-quan)
2. [Bên trong app trên Windows](#2-bên-trong-app-trên-windows)
   - [2.4. LawOps làm gì trên chính máy Windows cài nó](#24-lawops-làm-gì-trên-chính-máy-windows-cài-nó)
3. [Kết nối SSH và terminal](#3-kết-nối-ssh-và-terminal)
4. [Root shell dùng chung cho các công cụ](#4-root-shell-dùng-chung-cho-các-công-cụ)
5. [Trình duyệt file (SFTP)](#5-trình-duyệt-file-sftp)
6. [Các công cụ trên server](#6-các-công-cụ-trên-server)
   - [6.1. Tổng quan server](#61-tổng-quan-server)
   - [6.2. Service & log](#62-service--log)
   - [6.3. Cấu hình mạng](#63-cấu-hình-mạng)
   - [6.4. Kiểm tra mạng](#64-kiểm-tra-mạng-chạy-từ-server)
   - [6.5. Chạy lệnh trên nhiều server](#65-chạy-lệnh-trên-nhiều-server)
   - [6.6. Ổ đĩa & LVM](#66-ổ-đĩa--lvm)
   - [6.7. Tên máy & giờ](#67-tên-máy--giờ)
   - [6.8. SSH tunnel](#68-ssh-tunnel)
   - [6.9. Tường lửa](#69-tường-lửa)
   - [6.10. User & SSH key](#610-user--ssh-key)
7. [Internet cho server (uplink + proxy-guard)](#7-internet-cho-server-uplink--proxy-guard)
8. [Cửa sổ công cụ: nổi, thu nhỏ, tách ra](#8-cửa-sổ-công-cụ-nổi-thu-nhỏ-tách-ra)
9. [Dữ liệu lưu trên máy Windows](#9-dữ-liệu-lưu-trên-máy-windows)
10. [Dấu vết để lại trên server](#10-dấu-vết-để-lại-trên-server)
11. [CLI lawops](#11-cli-lawops)
12. [Cập nhật, cài đặt, phát hành](#12-cập-nhật-cài-đặt-phát-hành)
13. [Nguyên tắc an toàn trong code](#13-nguyên-tắc-an-toàn-trong-code)
14. [Giới hạn đã biết và chỗ lệch với SPEC](#14-giới-hạn-đã-biết-và-chỗ-lệch-với-spec)

## 1. Tổng quan

LawOps là một chương trình Windows duy nhất (`LawOps.exe`). Giao diện là trang HTML chạy trong WebView2 (Edge), terminal là xterm.js. Mọi việc với server do phần lõi viết bằng Go làm, qua **một kết nối SSH cho mỗi tab**. Trên kết nối đó, tuỳ việc, app mở thêm các kênh (channel) SSH riêng:

| Kênh trên cùng kết nối SSH | Dùng cho | Chạy bằng quyền |
|---|---|---|
| Shell tương tác có PTY | Terminal bạn gõ | User đăng nhập |
| Subsystem `sftp` | Trình duyệt file | User đăng nhập |
| `sudo -S ... sftp-server` | Trình duyệt file "bằng root" | root (qua sudo) |
| Root shell `sudo -S ... sh -s` | Service & log, Cấu hình mạng, Ổ đĩa, Tên máy & giờ, User & SSH key, Tường lửa | root (qua sudo), mở một lần, dùng chung |
| Phiên `sh -s` riêng | Tổng quan server | User đăng nhập |
| Phiên `bash -s` / `sh -s` riêng (có thể qua sudo) | Chạy lệnh nhiều server, Kiểm tra mạng | User hoặc root |
| `direct-tcpip` (cổng local trên Windows) | SSH tunnel `-L`, SOCKS `-D` | User đăng nhập |
| `tcpip-forward` (reverse, `127.0.0.1` trên server) + lệnh `sudo -n proxy-guard` | Internet cho server | root qua quy tắc sudoers hẹp |

**Không có agent nào được cài lên server để dùng terminal, file hay công cụ.** Các công cụ gửi script shell qua stdin rồi đọc kết quả. Thứ duy nhất được cài là `proxy-guard`, và chỉ khi bạn bật Internet cho server và đồng ý cài.

```mermaid
flowchart LR
  subgraph WIN["Máy Windows của bạn"]
    UI["Giao diện HTML + xterm.js<br/>trong WebView2"]
    GO["Lõi Go<br/>desktop.Manager"]
    DATA[("%AppData%\lawops<br/>sessions.json, known_hosts,<br/>config.yaml, audit.jsonl, ...")]
    SSHDIR[("~/.ssh<br/>config, key, known_hosts<br/>chỉ đọc")]
    PROXY["Proxy nội bộ<br/>chỉ cho domain trong allowlist"]
    UI <-->|"gọi hàm + sự kiện Wails"| GO
    GO --- DATA
    GO --- SSHDIR
    GO --- PROXY
  end
  subgraph SRV["Server Linux"]
    SSHD["sshd"]
    PTY["Shell tương tác (PTY)"]
    ROOT["Root shell cho công cụ<br/>sudo -S sh -s"]
    SFTP["sftp-server"]
    RUN["Phiên chạy lệnh,<br/>kiểm tra mạng, tổng quan"]
    GUARD["proxy-guard<br/>chỉ khi bật Internet"]
  end
  GO ==>|"mỗi tab một kết nối SSH"| SSHD
  SSHD --> PTY
  SSHD --> ROOT
  SSHD --> SFTP
  SSHD --> RUN
  SSHD --> GUARD
  GUARD -.->|"127.0.0.1:cổng ngẫu nhiên<br/>reverse forward qua SSH"| PROXY
  PROXY -->|"chỉ domain được phép"| NET(("Internet"))
  GO -->|"kiểm tra bản mới"| GH(("GitHub Releases"))
```

## 2. Bên trong app trên Windows

### 2.1. Một file exe, hai nửa

- `LawOps.exe` build bằng Go + Wails v2 (`-tags desktop,production`, `-H windowsgui`: không có cửa sổ console). Giao diện (`index.html`, `app.js`, `app.css`, xterm.js) được nhúng thẳng vào exe, không có bước build JavaScript ([main.go](../cmd/lawops-gui/main.go)).
- Nửa giao diện gọi nửa Go qua `window.go.main.App.<Hàm>` (76 hàm, mỗi hàm trả Promise; lỗi Go thành lỗi Promise). Go báo ngược lên giao diện bằng sự kiện:

| Sự kiện | Nội dung | Phát từ |
|---|---|---|
| `tab:state` | Trạng thái tab: đang kết nối / đã kết nối / đã đóng / lỗi, host key, phiên bản SSH server, thời điểm kết nối, trạng thái Internet | [desktop.go](../internal/desktop/desktop.go) |
| `term:data` | Output terminal (base64) | desktop.go |
| `prompt`, `prompt:done` | Hỏi host key, mật khẩu, passphrase, sudo, xác nhận; rút lại câu hỏi | [prompts.go](../internal/desktop/prompts.go) |
| `files:transfer` | Tiến độ upload/download | [files.go](../internal/desktop/files.go) |
| `run:out`, `run:end`, `run:done` | Output và kết quả chạy lệnh / kiểm tra mạng | [run.go](../internal/desktop/run.go) |
| `update:progress` | Tiến độ tải bản cập nhật | [update.go](../cmd/lawops-gui/update.go) |

- `App` ([app.go](../cmd/lawops-gui/app.go)) chỉ là lớp chuyển tiếp; lõi thật nằm ở `internal/desktop`, không phụ thuộc giao diện.
- Content-Security-Policy của trang chỉ cho tải script, style, ảnh từ chính app (`'self'`).
- Cần WebView2 Runtime (có sẵn trên Windows 10/11 cập nhật). Dữ liệu của WebView2 (localStorage chứa tuỳ chọn giao diện) nằm trong `%AppData%\lawops\webview`.

### 2.2. Khởi động và thoát

```mermaid
flowchart TD
  S["Chạy LawOps.exe"] --> M["Giữ mutex LawOps.App<br/>(để trình cài đặt biết app đang chạy)"]
  M --> D["Tìm thư mục dữ liệu %AppData%\lawops<br/>(lần đầu: chuyển từ %AppData%\lawbridge nếu có)"]
  D --> N["Tạo các kho: sessions.json, scripts.json, tunnels.json"]
  N --> W["Mở cửa sổ 1280x800, nạp giao diện"]
  W --> A["Mở audit.jsonl, tạo desktop.Manager<br/>(known_hosts, ~/.ssh/config, ssh-agent, ident SSH-2.0-Go)"]
  A --> U["8 giây sau: kiểm tra bản mới trên GitHub, rồi 6 giờ một lần"]
  X["Bấm X đóng cửa sổ"] --> Q{"Còn tab đang kết nối?"}
  Q -->|"không"| C["Đóng"]
  Q -->|"có"| ASK["Hỏi: Thoát LawOps? N phiên SSH đang mở<br/>(và K server đang bật Internet sẽ được trả lại như cũ)"]
  ASK -->|"Có"| SD["Mỗi tab, song song: tắt tunnel, tắt Internet<br/>(guard trả server về như cũ), đóng shell, đóng kết nối<br/>chờ tối đa khoảng 12 giây"]
  SD --> C
```

- Mutex `LawOps.App` **không** chặn mở hai cửa sổ LawOps cùng lúc; nó chỉ để trình cài đặt/gỡ cài đặt biết app đang chạy ([appmutex_windows.go](../cmd/lawops-gui/appmutex_windows.go)). Hai bản cùng chạy sẽ dùng chung các file dữ liệu; file được ghi kiểu nguyên tử (ghi file tạm, fsync, đổi tên) nên không hỏng, nhưng bản ghi sau thắng.
- Lỗi lúc khởi động (không có console) được ghi vào `%AppData%\lawops\error.log`.

### 2.3. Bố cục giao diện

- **Cột trái** có ba thẻ: **Server** (kết nối nhanh `user@host[:port]` hoặc alias trong `~/.ssh/config`, chọn SSH key, danh sách server đã lưu), **File** (trình duyệt SFTP của tab đang chọn), **Công cụ** (10 công cụ; bị khoá khi tab chưa kết nối, riêng "Chạy lệnh" chỉ cần có một tab đã kết nối).
- **Thanh tab** phía trên: mỗi tab một server. Menu chuột phải: kết nối lại, nhân bản tab, sửa thông tin kết nối, lưu thành server, bật/tắt Internet, gỡ proxy-guard, đóng tab. Chế độ **gõ chung** (Ctrl+Shift+M) gửi phím gõ tới mọi tab được tích và đang kết nối.
- **Terminal** xterm.js: cuộn lại 10 000 dòng; chọn là copy, chuột phải là dán (kiểu PuTTY); dán nhiều dòng thì hỏi trước, trừ khi shell bật bracketed paste. Terminal đang hiện trên màn hình vẽ bằng GPU (WebGL, tối đa 6 terminal cùng lúc); máy không có GPU dùng được hoặc mất ngữ cảnh GPU thì tự quay về vẽ bằng HTML. Tab không được chọn vẫn nhận output nhưng không được vẽ cho tới khi mở lại; output từ server được gộp thành từng khối tối đa 64 KiB trước khi gửi lên giao diện.
- **Thanh trạng thái** dưới cùng: trạng thái kết nối, host key (`loại SHA256:...`), các cửa sổ công cụ đang mở (dock), số tunnel, nút Internet (`tắt / Đang bật... / bật · đến HH:MM / Đang tắt...`), thời gian đã kết nối, cỡ terminal.
- **Màn hình chào** khi chưa có tab: ô kết nối, tối đa 6 server dùng gần đây, danh sách phím tắt.

### 2.4. LawOps làm gì trên chính máy Windows cài nó

Tóm gọn: LawOps chạy bằng quyền của bạn, không cần quyền admin. Nó không cài service, driver hay tác vụ hẹn giờ, không sửa cấu hình Windows, không mở cổng nào ra ngoài mạng. Mọi thứ nó ghi nằm trong `%AppData%\lawops`, `%TEMP%\LawOps-update`, thư mục cài đặt và những file bạn tự chọn nơi lưu.

```mermaid
flowchart LR
  subgraph PC["Máy Windows (quyền user của bạn, không cần admin)"]
    direction TB
    EXE["LawOps.exe<br/>một tiến trình Go + WebView2"]
    subgraph IN["Chỉ đọc"]
      SSHCFG["~/.ssh/config, known_hosts,<br/>id_ed25519, id_ecdsa, id_rsa, key bạn chọn"]
      AGENT["ssh-agent của Windows<br/>\\.\pipe\openssh-ssh-agent<br/>hoặc SSH_AUTH_SOCK"]
    end
    subgraph OUT["Ghi"]
      DATA["%AppData%\lawops\<br/>sessions, scripts, tunnels, known_hosts,<br/>config.yaml, audit.jsonl, error.log, webview\"]
      UPD["%TEMP%\LawOps-update\<br/>file cài đặt bản mới"]
      USERF["File bạn chọn nơi lưu:<br/>tải về từ server, Lưu log, Lưu kết quả"]
    end
    subgraph LISTEN["Cổng nghe, chỉ 127.0.0.1"]
      TUN["Tunnel -L / SOCKS -D<br/>cổng bạn chọn"]
      CTL["Cổng điều khiển của lawops connect (CLI)<br/>cổng ngẫu nhiên + mã bí mật"]
    end
    OS["Clipboard, kéo thả file,<br/>hộp chọn file / thư mục,<br/>mutex LawOps.App"]
  end
  EXE --- IN
  EXE --- OUT
  EXE --- LISTEN
  EXE --- OS
  EXE ==>|"TCP 22 hoặc cổng SSH<br/>(qua jump host nếu có)"| SRV(("Server"))
  EXE -->|"HTTPS api.github.com,<br/>github.com"| GH(("GitHub"))
  EXE -->|"chỉ khi bật Internet cho server:<br/>domain trong allowlist"| NET(("Internet"))
  EXE -->|"bản cập nhật"| SETUP["LawOps-Setup.exe<br/>/SILENT"]
  EXE -->|"nút Thư mục dữ liệu"| EXP["explorer.exe"]
  EXE -->|"nút mở trang phát hành"| BR["Trình duyệt mặc định"]
```

#### Chương trình mà LawOps chạy trên Windows

Chỉ có ba chương trình, và chỉ khi bạn bấm:

| Khi nào | Chạy gì |
|---|---|
| Bấm "Thư mục dữ liệu" | `explorer.exe %AppData%\lawops` |
| Cập nhật (bản cài bằng Setup) | `%TEMP%\LawOps-update\LawOps-Setup-X.Y.Z.exe /SILENT /SUPPRESSMSGBOXES /NOCANCEL /update=1`. LawOps tự thoát; Setup chờ nó thoát hẳn, cài đè rồi mở lại app |
| Mở trang phát hành / trang tải về | Trình duyệt mặc định, chỉ với địa chỉ `https://github.com/lawless0910/LawOps/...` (địa chỉ khác bị thay bằng trang bản mới nhất) |

LawOps **không** gọi `ssh.exe`, PuTTY, PowerShell hay cmd. SSH, SFTP, tunnel, proxy đều viết bằng Go bên trong tiến trình. File `~/.ssh/config` không thể khiến app chạy lệnh local: `ProxyCommand` bị từ chối, `Match exec` coi như không khớp (mục 3.1).

#### Kết nối mạng

| Hướng | Tới đâu | Khi nào |
|---|---|---|
| Ra | Server SSH (cổng trong `user@host:port` hoặc `~/.ssh/config`), hoặc jump host trước | Mỗi tab một kết nối TCP. Keepalive TCP 30 giây |
| Ra | `api.github.com` (hỏi bản mới nhất), `github.com` và máy chủ tải file của GitHub (tải bản cài đặt) | 8 giây sau khi mở, rồi 6 giờ một lần, hoặc khi bạn bấm. Chỉ gửi `User-Agent: LawOps-updater`. Dùng proxy trong biến môi trường `HTTPS_PROXY` nếu có; **không** đọc proxy hệ thống của Windows |
| Ra | Các domain trong allowlist | Chỉ khi một server đang bật Internet. Phân giải DNS bằng DNS của Windows, nối thẳng từ card mạng của máy bạn (không qua proxy công ty, không qua VPN riêng nào ngoài định tuyến của Windows). Với bên ngoài, lưu lượng của server trông như đi ra từ máy bạn |
| Nghe | `127.0.0.1:<cổng>` của tunnel | Khi bạn bật tunnel. Chỉ máy này nối được, máy khác trong LAN thì không |
| Nghe | `127.0.0.1:<cổng ngẫu nhiên>` | Chỉ CLI `lawops connect`, để `lawops stop` dừng được nó; cần mã bí mật 32 byte trong file `run\<host>.json` |

Tính năng Internet **không mở cổng nào trên Windows**: proxy chạy trong tiến trình và nhận dữ liệu qua kênh SSH ngược mà server mở tới nó (`tcpip-forward` trên `127.0.0.1` **của server**). Vì vậy tường lửa Windows không phải mở gì.

#### File và registry

| Nơi | Ai ghi | Ghi gì |
|---|---|---|
| `%AppData%\lawops\` | App và CLI | Xem mục 9. Thư mục tạo với quyền 0700 (Windows bỏ qua phần lớn bit quyền kiểu Unix; thư mục nằm trong hồ sơ của bạn nên user khác bình thường không đọc được) |
| `%AppData%\lawops\webview\` | WebView2 | Bộ nhớ đệm của trình duyệt nhúng và localStorage (tuỳ chọn giao diện) |
| `%TEMP%\LawOps-update\` | App | File cài đặt bản mới. Bị xoá sạch ở lần cập nhật kế tiếp |
| Thư mục bạn chọn khi tải file về | App | File tải từ server. **Không ghi đè** file đã có: trùng tên thì thành `ten (1).ext`, `ten (2).ext`...; file mở với cờ "chỉ tạo mới". Lỗi hoặc huỷ giữa chừng thì xoá file dở. Link, thiết bị trên server bị bỏ qua. Ký tự Windows không cho phép trong tên (`\ : * ? " < > \|`, ký tự điều khiển) thành `_` |
| `Downloads` (mặc định) hoặc nơi bạn chọn | App | "Lưu log" (Service & log), "Lưu kết quả" (Chạy lệnh): hộp Save của Windows, file văn bản |
| Thư mục cài đặt | Setup | `%LocalAppData%\Programs\LawOps\` (cài cho riêng bạn, mặc định) hoặc `C:\Program Files\LawOps\` (cài cho mọi người, cần admin): `LawOps.exe`, `THIRD_PARTY_NOTICES.txt`, `unins000.exe`, `unins000.dat` |
| Start Menu, Desktop | Setup | Lối tắt LawOps (Desktop chỉ khi bạn tích) |
| Registry | **Chỉ Setup** | Khoá gỡ cài đặt chuẩn của Inno Setup: `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\{FBF34849-4723-49B9-830A-6661B9EF51D6}_is1` (hoặc `HKLM\...` khi cài cho mọi người). Bản thân LawOps.exe **không đọc hay ghi registry** |

#### Tích hợp với Windows

- **Mutex `LawOps.App`** (và `Global\LawOps.App`): tạo lúc mở app, để Setup biết app đang chạy mà chờ. Không ngăn mở hai cửa sổ LawOps.
- **ssh-agent**: nếu bạn bật service "OpenSSH Authentication Agent" của Windows (hoặc đặt `SSH_AUTH_SOCK`, `IdentityAgent`), app xin agent ký khi đăng nhập. App không bật chuyển tiếp agent (agent forwarding) lên server.
- **Clipboard**: chỉ ghi khi bạn chọn chữ trong terminal hoặc bấm nút Chép / Copy; chỉ đọc khi bạn chuột phải để dán vào terminal.
- **Kéo thả**: kéo file từ Explorer vào trình duyệt file là upload lên thư mục đang mở trên server.
- **Hộp chọn file / thư mục của Windows**: chọn SSH key, chọn file hay thư mục để upload, chọn thư mục tải về, chọn nơi lưu.
- **Cửa sổ tách ra** (mục 8) là cửa sổ popup của chính WebView2, không phải tiến trình mới.

#### Sơ đồ: một tab, nhìn từ phía Windows

```mermaid
sequenceDiagram
  autonumber
  participant U as Bạn
  participant W as Giao diện (WebView2)
  participant G as Lõi Go
  participant F as File trên máy
  participant S as Server
  U->>W: Gõ user@host, Enter
  W->>G: Connect(...)
  G->>F: Đọc ~/.ssh/config, key, known_hosts của bạn và của LawOps
  G->>S: TCP + SSH handshake (ident SSH-2.0-Go)
  alt Server chưa biết
    G-->>W: Hỏi tin host key
    W-->>G: Tin tưởng
    G->>F: Ghi thêm một dòng vào %AppData%\lawops\known_hosts
  end
  G->>S: Đăng nhập: key, agent, rồi mật khẩu (hỏi bạn, không lưu)
  G->>S: Mở shell có PTY
  loop Khi đang dùng
    U->>W: Gõ phím
    W->>G: Dữ liệu terminal
    G->>S: Gửi qua kênh SSH
    S-->>G: Output
    G-->>W: term:data
  end
  U->>W: Lưu server
  W->>G: SaveSession
  G->>F: Ghi sessions.json (file tạm, fsync, đổi tên)
```

## 3. Kết nối SSH và terminal

Code: [internal/sshx/](../internal/sshx/) (giao thức SSH, xác thực, host key, shell), [internal/sshhost/](../internal/sshhost/) và [internal/sshconfig/](../internal/sshconfig/) (đọc `~/.ssh/config`), [internal/desktop/desktop.go](../internal/desktop/desktop.go) (tab), [internal/desktop/prompts.go](../internal/desktop/prompts.go) (hỏi người dùng). Thư viện: `golang.org/x/crypto/ssh`.

```mermaid
sequenceDiagram
  autonumber
  participant UI as Giao diện
  participant G as LawOps (Go)
  participant K as known_hosts
  participant S as Server (sshd)
  UI->>G: Connect(server đã lưu, hoặc user@host gõ nhanh)
  G->>G: Đọc sessions.json và ~/.ssh/config: HostName, User, Port, IdentityFile, ProxyJump
  G-->>UI: Trả id tab ngay, các bước sau báo bằng sự kiện tab:state
  opt Có jump host (ProxyJump)
    G->>S: Kết nối jump host trước (kiểm tra host key như thường),<br/>rồi mở kênh direct-tcpip tới server đích qua nó
  end
  G->>S: TCP tới host:port (chờ tối đa 15 giây), ident SSH-2.0-Go
  S-->>G: Host key của server
  G->>K: Tra known_hosts của LawOps + ~/.ssh/known_hosts
  alt Đã biết và khớp
    K-->>G: OK, kết nối tiếp
  else Server lần đầu
    G-->>UI: Hỏi: loại key + vân tay SHA256 (nút Huỷ được chọn sẵn)
    UI-->>G: Tin tưởng và kết nối
    G->>K: Ghi thêm vào %AppData%\lawops\known_hosts
  else Key khác với lần trước
    G-->>UI: CẢNH BÁO host key đã thay đổi. Từ chối, không có cách bỏ qua
  end
  G->>S: Xác thực: key đã chọn và IdentityFile, ssh-agent, key mặc định,<br/>rồi keyboard-interactive, password (mỗi loại tối đa 3 lần)
  G->>S: Mở phiên: pty-req xterm-256color + cỡ cửa sổ, rồi shell
  loop Trong lúc dùng
    S-->>G: Output, đọc từng khối 32 KiB
    G-->>UI: term:data (base64)
    UI-->>G: Ack số byte đã vẽ xong
    UI->>G: Write: phím gõ, gửi lần lượt theo thứ tự
    G->>S: keepalive@openssh.com mỗi 15 giây
  end
```

### 3.1. Từ chữ bạn gõ tới địa chỉ thật

- Dạng chấp nhận: `user@host`, `user@host:port`, `user@[IPv6]:port`, `host`, alias trong `~/.ssh/config`. Cổng mặc định 22. Host và user bị từ chối nếu có dấu cách, ký tự điều khiển, `/ \ @ [ ] ' "` hay dấu backtick ([target.go](../internal/sshx/target.go)).
- `~/.ssh/config` được đọc (kể cả `Include`, `Host` với `*`, `?`, `!`, `Match host/originalhost/user/localuser/all`). Dùng các dòng: `HostName`, `User`, `Port`, `IdentityFile`, `ProxyJump`, `IdentitiesOnly`, `IdentityAgent`.
  - `ProxyCommand` bị **từ chối** (báo dùng ProxyJump thay thế). `Match exec` và các điều kiện lạ khác coi như không khớp, nên **không có lệnh local nào được chạy** từ file config.
  - `StrictHostKeyChecking`, `UserKnownHostsFile` bị bỏ qua: không thể dùng file config để nới lỏng kiểm tra host key.
- GUI không tự đoán user: thiếu user (và config không có `User`) thì báo "hãy nhập cả user, ví dụ root@10.0.0.5". CLI thì lấy tên user Windows.
- Jump host: ô ProxyJump trong hộp server (`a,b` là chuỗi nhảy, `none` là kết nối thẳng, để trống là theo `~/.ssh/config`). ProxyJump của chính jump host không được đi theo.
- Kết quả phân giải được giữ cho tab; "Kết nối lại" dùng lại nó. Sửa `~/.ssh/config` chỉ có tác dụng với tab mới hoặc khi "Sửa thông tin kết nối".

### 3.2. Xác thực

Thứ tự thử ([auth.go:43-130](../internal/sshx/auth.go#L43-L130)):

1. **Public key**, gom theo thứ tự và bỏ trùng theo vân tay:
   - key bạn chọn cho server (hoặc key của "kết nối nhanh"), rồi các `IdentityFile` trong `~/.ssh/config`. Key có passphrase thì hỏi passphrase (tối đa 3 lần);
   - key trong ssh-agent: `SSH_AUTH_SOCK`, nếu không có thì agent OpenSSH của Windows (`\\.\pipe\openssh-ssh-agent`). Pageant chưa hỗ trợ;
   - `id_ed25519`, `id_ecdsa`, `id_rsa` trong `~/.ssh`, chỉ khi không có key nào được chỉ định.
   - Key PuTTY `.ppk` bị từ chối, kèm hướng dẫn xuất sang OpenSSH bằng PuTTYgen.
2. **keyboard-interactive** (ví dụ OTP): mỗi vòng có câu hỏi thành một hộp hỏi, tối đa 3 lần.
3. **password**: hộp hỏi mật khẩu, tối đa 3 lần.

**Mật khẩu, passphrase, câu trả lời không bao giờ được lưu**: chỉ nằm trong bộ nhớ trong lúc đăng nhập. Ô nhập bị xoá khỏi trang ngay sau khi trả lời. `sessions.json` không có trường bí mật nào.

### 3.3. Host key

- Hai nguồn: `%AppData%\lawops\known_hosts` (của LawOps, được ghi thêm) và `%USERPROFILE%\.ssh\known_hosts` (chỉ đọc, không bao giờ sửa). Đọc lại mỗi lần kết nối.
- **Khớp**: kết nối tiếp. **Bị thu hồi** (`@revoked`): từ chối.
- **Server mới**: hộp "Server lần đầu kết nối" hiện host, loại key, vân tay SHA256, và gợi ý so với `ssh-keygen -lf /etc/ssh/ssh_host_<type>_key.pub` trên server. Nút Huỷ được chọn sẵn để một lần lỡ bấm Enter không tin nhầm. Tin tưởng thì dòng `host` (hoặc `[host]:port`) được ghi thêm vào known_hosts của LawOps, dạng chữ thường, không băm.
- **Key đã đổi**: từ chối cứng. Terminal in chữ đỏ "CẢNH BÁO: host key của X đã thay đổi, LawOps từ chối kết nối... có thể đang có tấn công man-in-the-middle", kèm file và dòng cần xoá nếu việc đổi key là thật. Không có cờ hay nút nào để bỏ qua.
- Với server đã biết, LawOps ưu tiên đúng loại key đã lưu khi thương lượng thuật toán, để server có nhiều loại key không bị hiểu nhầm là "đổi key".
- Mỗi jump host cũng được kiểm tra host key y như vậy.

### 3.4. Terminal và luồng dữ liệu

- Phiên tương tác: `pty-req` với `TERM=xterm-256color`, cỡ cửa sổ theo terminal (giới hạn 1-1000), rồi `shell` (shell đăng nhập của user). Không gửi biến môi trường, không chuyển tiếp agent, không X11 (có test bảo đảm điều này).
- Output đọc từng khối 32 KiB, gửi lên giao diện dạng base64. Giao diện báo lại số byte đã vẽ (gộp tới 64 KiB hoặc 20 ms). Nếu hơn 1 MiB chưa được báo, Go tạm ngừng đọc (tối đa 3 giây mỗi lần) để server tự chậm lại; nhờ vậy lệnh in ồ ạt không làm treo giao diện.
- Phím gõ được gửi lần lượt từng lệnh gọi một (Wails chạy các lệnh gọi song song, gửi rời có thể đảo thứ tự).
- Đổi cỡ cửa sổ: chờ 60 ms cho ổn định rồi gửi `window-change`.
- Keepalive: `keepalive@openssh.com` mỗi 15 giây; 3 lần liền không trả lời (khoảng 45 giây) thì coi là mất kết nối. TCP keepalive 30 giây.
- Hết giờ: kết nối TCP 15 giây; đăng nhập 3 phút (tính cả thời gian bạn gõ mật khẩu).

### 3.5. Mất kết nối, kết nối lại, đóng tab

```mermaid
stateDiagram-v2
  [*] --> connecting: Connect / Kết nối lại / Enter
  connecting --> connected: đăng nhập xong, có shell
  connecting --> failed: lỗi (host key, xác thực, DNS, timeout...)
  connected --> closed: shell kết thúc hoặc mất kết nối
  failed --> connecting: nhấn Enter trong terminal
  closed --> connecting: nhấn Enter trong terminal
  connected --> [*]: đóng tab
  closed --> [*]: đóng tab
  failed --> [*]: đóng tab
```

- Khi shell kết thúc: chờ shell xong, **tắt Internet trước** (guard trả server về như cũ, chờ tối đa 10 giây), rồi mới đóng kết nối, in "[Phiên đã kết thúc / mã thoát N / Mất kết nối tới server, nhấn Enter để kết nối lại]".
- Không có tự kết nối lại: bạn nhấn Enter hoặc chọn "Kết nối lại".
- Đóng tab: huỷ đăng nhập đang dở, rút các câu hỏi đang chờ, rồi ở nền: tắt tunnel, tắt Internet, đóng shell, đóng kết nối. Cửa sổ công cụ của tab đó cũng đóng.
- "Sửa thông tin kết nối" (đổi user, host, key, jump): kiểm tra trước, rồi tắt tunnel, Internet, đóng kết nối cũ và kết nối lại với thông tin mới.
- Lỗi được dịch sang tiếng Việt: host key đổi, từ chối, huỷ, key PuTTY, thiếu file key, xác thực sai (kèm danh sách cách đã thử), không phân giải được tên, bị từ chối kết nối, hết giờ, không có thuật toán chung.

## 4. Root shell dùng chung cho các công cụ

Sáu công cụ cần quyền root: Service & log, Cấu hình mạng, Ổ đĩa & LVM, Tên máy & giờ, User & SSH key, Tường lửa. Chúng **dùng chung một root shell cho mỗi tab**, nên mật khẩu sudo chỉ hỏi một lần dù mở nhiều công cụ. Code: [internal/desktop/net.go](../internal/desktop/net.go) (root shell), [internal/desktop/files_sudo.go](../internal/desktop/files_sudo.go) (`startSudo`), [internal/desktop/internet.go](../internal/desktop/internet.go) (hộp hỏi mật khẩu sudo).

```mermaid
sequenceDiagram
  autonumber
  participant T as Cửa sổ công cụ
  participant G as LawOps (Go)
  participant S as Server
  T->>G: Mở công cụ (toolOpen: thêm tên công cụ vào danh sách của tab)
  alt Tab chưa có root shell còn sống
    G->>S: Phiên exec mới (không PTY): sh -c '... sudo -S -p SUDO-PASSWORD: sh -c ... exec sh -s'
    alt sudo cần mật khẩu
      S-->>G: stderr: SUDO-PASSWORD:
      G-->>T: Hỏi Mật khẩu sudo (dùng cho lệnh này, không lưu)
      T-->>G: Mật khẩu
      G->>S: Mật khẩu + xuống dòng vào stdin (sudo -S đọc ở đây)
    end
    S-->>G: stderr: ROOT-READY
  end
  loop Mỗi lần đọc hoặc thao tác (lần lượt từng cái)
    G->>S: ( script ), stdin là /dev/null, gộp stderr,<br/>rồi in dòng END-xxxxxxxxxxxxxxxx kèm mã thoát
    S-->>G: Output ... dòng END-xxxxxxxxxxxxxxxx mã-thoát
  end
  T->>G: Đóng công cụ (toolClose)
  alt Không còn công cụ nào của tab đang mở
    G->>S: Đóng root shell
  end
```

### 4.1. Lệnh khởi động root shell

```sh
sh -c 'echo "SSHC $SSH_CONNECTION" >&2;
       if [ "$(id -u)" = 0 ]; then echo ROOT-READY >&2; exec sh -s; fi;
       LC_ALL=C exec sudo -S -p SUDO-PASSWORD: sh -c "echo ROOT-READY >&2; exec sh -s"'
```

(trong code là một dòng, ở đây ngắt dòng cho dễ đọc)

- Ghi lại `$SSH_CONNECTION` trước khi sudo (sudo xoá biến này). Công cụ mạng và tường lửa dùng nó để biết bạn đang SSH vào qua IP và card nào, rồi cảnh báo hoặc chặn thay đổi có thể cắt chính kết nối đó.
- Đã là root thì không gọi sudo.
- `sudo -S` đọc mật khẩu từ stdin; `-p SUDO-PASSWORD:` đặt dấu nhắc riêng để app nhận ra; `LC_ALL=C` để thông báo lỗi của sudo là tiếng Anh, app dịch được:

| sudo báo | App báo |
|---|---|
| not in the sudoers / is not allowed / may not run sudo | user này không được dùng sudo |
| incorrect password | sai mật khẩu quá số lần |
| must have a tty / requiretty | server bắt sudo phải có tty, không mở được bằng root |
| command not found (sudo) | server không có sudo |

- **Mật khẩu sudo không được giữ lại.** Mỗi lần phải mở root shell mới (lần đầu, sau khi kết nối lại, sau khi đóng hết công cụ) thì hỏi lại, trừ khi sudo trên server không đòi mật khẩu (NOPASSWD hoặc sudo còn nhớ phiên của nó). Đó là chính sách của server, không phải LawOps.
- Chỉ hỗ trợ `sudo` (không có doas, su).

### 4.2. Cách gửi một script và đọc kết quả

Mỗi lần công cụ cần đọc hay làm gì, Go ghi vào stdin của root shell:

```sh
(
<script do Go sinh ra>
) </dev/null 2>&1; echo; echo END-<16 ký tự hex ngẫu nhiên> $?
```

- Chuỗi `END-...` ngẫu nhiên cho mỗi lần chạy, nên output của script không thể giả dòng kết thúc.
- Ngoặc `( )` là subshell: `cd`, biến, `exit` trong script không ảnh hưởng lần sau. `</dev/null` để script không nuốt lệnh tiếp theo.
- Đọc từng dòng tới dòng `END-...`; phần sau là mã thoát. Ý định của code: mã khác 0 thì báo "lệnh trên server dừng với mã N". **Thực tế mã này luôn là 0** vì `$?` được đọc sau lệnh `echo` (lỗi đã biết, mục 14.1).
- Các thao tác ghi (service, ổ đĩa, giờ, user) còn tự in thêm `@@rc <mã>` ở cuối (cũng mắc lỗi trên); các script đọc in `@@end` để biết đã đọc hết. Mạng và tường lửa dùng dấu riêng do script in ra (`NETCFG-OK`, `@@done`, `@@failed`).
- Mỗi tab chạy **lần lượt từng script** (có khoá), không chồng nhau.
- Hết giờ hoặc bị huỷ thì **giết luôn root shell** thay vì dùng lại một shell đang in dở. Lần sau sẽ mở root shell mới.
- Shell gắn với kết nối hiện tại: sau khi kết nối lại, root shell cũ không bao giờ được dùng lại.

| Thao tác | Giới hạn thời gian |
|---|---|
| Mở Cấu hình mạng / áp dụng | 3 phút / 5 phút |
| Mở Service & log / xem chi tiết, log / thao tác | 3 phút / 1 phút / 2 phút |
| Đọc ổ đĩa / một bước nới rộng / nới filesystem | 2 phút / 5 phút / 30 phút |
| Tên máy & giờ, User & SSH key: đọc / sửa | 1 phút / 2 phút |
| Tường lửa: mở root shell / đọc, áp dụng, hoàn tác, giữ / hẹn giờ | 3 phút / 2 phút / 1 phút |

### 4.3. Không phải công cụ nào cũng dùng root shell

| Công cụ / chức năng | Chạy thế nào |
|---|---|
| Tổng quan server | Phiên riêng `sh -s` bằng **user đăng nhập**, giới hạn 30 giây |
| Chạy lệnh nhiều server, Kiểm tra mạng | Mỗi server một phiên riêng, user đăng nhập hoặc sudo cho riêng lần chạy đó (mục 6.4, 6.5) |
| File "bằng root" | Phiên riêng `sudo -S ... sftp-server` (mục 5.3) |
| SSH tunnel | Kênh `direct-tcpip`, không chạy lệnh nào |
| Internet | `sudo -n /usr/local/sbin/proxy-guard ...` qua quy tắc sudoers riêng (mục 7) |

### 4.4. Dấu vết của root shell trên server

- sudo ghi log mỗi lần mở root shell, với dòng lệnh `sh -c "echo ROOT-READY >&2; exec sh -s"`. Các script công cụ chạy bên trong `sh -s` qua stdin nên sudo không ghi từng lệnh (trừ khi server bật ghi log I/O của sudo hay auditd).
- Một tiến trình `sh -s` chạy bằng root tồn tại chừng nào còn công cụ đang mở trên tab đó.
- Các dấu hiệu nhận biết đều là từ chung chung: `SUDO-PASSWORD:`, `ROOT-READY`, `SSHC`, `END-<hex>`, `@@rc`, `@@end`. Không có tên app.

## 5. Trình duyệt file (SFTP)

Thẻ **File** ở cột trái duyệt file của server thuộc tab đang chọn, trên chính kết nối SSH của tab. Code: [internal/desktop/files.go](../internal/desktop/files.go), [internal/desktop/files_sudo.go](../internal/desktop/files_sudo.go), thư viện `github.com/pkg/sftp`.

```mermaid
flowchart TD
  A["Mở thẻ File"] --> B["Kênh SFTP: subsystem sftp<br/>(bằng user đăng nhập, mở lần đầu dùng, giữ cho tới khi kết nối lại)"]
  B --> C["Liệt kê, tạo thư mục, tạo file, đổi tên/di chuyển,<br/>xoá, upload, download"]
  C -->|"server báo không có quyền"| D["Tự chuyển sang root:<br/>hỏi mật khẩu sudo nếu cần, rồi làm lại thao tác"]
  B -->|"bật công tắc root"| D
  D --> E["Phiên exec: LC_ALL=C sudo -S -p SUDO-PASSWORD: sh -c<br/>'tìm sftp-server, in SFTP-READY, exec nó'"]
  E --> F["Cùng các thao tác đó, nhưng bằng root<br/>(file mới tạo sẽ thuộc root)"]
  F -->|"tắt công tắc root hoặc kết nối lại"| B
```

### 5.1. Các thao tác (đều là gói tin SFTP, không chạy lệnh shell)

| Thao tác | Cách làm và bảo vệ |
|---|---|
| Liệt kê | `realpath` rồi `readdir`; symlink được `stat` để biết có phải thư mục; thư mục lên trước, sắp theo tên |
| Tạo thư mục | `mkdir` (không đệ quy) |
| Tạo file | Mở với `O_CREAT\|O_EXCL`: file đã có thì báo lỗi, không ghi đè |
| Đổi tên / di chuyển | Từ chối nếu đích đã có, rồi `rename`. Nhập đường dẫn tuyệt đối là di chuyển |
| Xoá | Đệ quy, hỏi xác nhận trước ("không hoàn tác được"). **Từ chối xoá `/`**. Dùng `lstat` nên symlink bị xoá chứ không đi theo |
| Upload | Kiểm tra trùng tên ở cấp trên cùng, hỏi "Ghi đè trên server?". Thư mục: tạo nếu chưa có rồi gộp vào. File: mở `O_CREAT\|O_TRUNC` rồi ghi đè tại chỗ, ghi song song nhiều khối. Symlink và file đặc biệt ở máy Windows bị bỏ qua. **Huỷ giữa chừng thì xoá file đang ghi dở trên server.** Kéo thả file từ Explorer vào cũng là upload |
| Download | Chọn thư mục đích (mặc định thư mục lần trước hoặc Downloads). **Không bao giờ ghi đè file trên Windows**: trùng tên thì thành `tên (1).ext`. Tên có ký tự Windows không cho phép (`\ : * ? " < > \|`) đổi thành `_`. Symlink và file đặc biệt trên server bị bỏ qua. Lỗi hay huỷ thì xoá file tải dở |
| Tiến độ | Sự kiện `files:transfer` (tối đa 1 lần / 150 ms), huỷ được từng lượt |
| "cd tới đây" | Gõ ` cd '<đường dẫn>'` vào terminal (có dấu cách đầu dòng) |

Lưu ý: file upload lên mang quyền mặc định của sftp-server và umask trên server (app không đặt quyền). Upload ghi đè trực tiếp (không ghi file tạm rồi đổi tên).

### 5.2. Bằng root

Lệnh chạy trên server (một phiên exec riêng, mật khẩu sudo đưa qua stdin khi được hỏi, giới hạn 5 phút):

```sh
LC_ALL=C sudo -S -p SUDO-PASSWORD: sh -c 'for p in /usr/lib/openssh/sftp-server /usr/libexec/openssh/sftp-server \
  /usr/lib/ssh/sftp-server /usr/libexec/sftp-server /usr/lib/sftp-server; do
  if [ -x "$p" ]; then echo SFTP-READY >&2; exec "$p"; fi; done; echo SFTP-NOT-FOUND >&2; exit 127'
```

- Sau `SFTP-READY`, stdin/stdout của phiên chính là đường SFTP tới `sftp-server` đang chạy bằng root. Không có file tạm, không chép qua `/tmp`, không cài gì.
- Không tìm thấy `sftp-server`: báo "không tìm thấy sftp-server trên server".
- Giữ quyền root cho tới khi tắt công tắc hoặc kết nối lại. Chú thích trên công tắc nhắc rằng file mới tạo sẽ thuộc root.
- Đổi qua lại user/root giữa lúc đang chuyển file sẽ cắt lượt chuyển đó.

## 6. Các công cụ trên server

Thẻ **Công cụ** ở cột trái có 10 công cụ. Mỗi công cụ mở thành một cửa sổ riêng gắn với server của tab đang chọn (mục 8). Không công cụ nào cài phần mềm lên server: tất cả gửi script shell qua kênh SSH rồi đọc kết quả.

| # | Công cụ | Quyền trên server | Chạy qua | Đọc | Có thể sửa gì |
|---|---|---|---|---|---|
| 6.1 | Tổng quan server | User đăng nhập | Phiên `sh -s` riêng | `/proc`, `df`, `systemctl --failed`, giờ, cần khởi động lại | Không gì |
| 6.2 | Service & log | root | Root shell chung | Danh sách service, unit file, journal hoặc file log | start, stop, restart, reload, enable, disable |
| 6.3 | Cấu hình mạng | root | Root shell chung | `ip`, file cấu hình mạng, `nmcli` | File cấu hình mạng của netplan, NetworkManager, networkd, ifupdown, network-scripts, wicked; áp dụng |
| 6.4 | Kiểm tra mạng | User (sudo tuỳ chọn) | Phiên riêng | DNS, ping, cổng TCP, HTTP, route | Không gì |
| 6.5 | Chạy lệnh | User hoặc sudo | Mỗi server một phiên riêng | Tuỳ script | Tuỳ script của bạn |
| 6.6 | Ổ đĩa & LVM | root | Root shell chung | `/sys/class/block`, blkid, df, LVM | Chỉ **nới rộng**: growpart, pvresize, lvextend, resize2fs, xfs_growfs, btrfs; quét lại dung lượng |
| 6.7 | Tên máy & giờ | root | Root shell chung | hostname, `/etc/hosts`, múi giờ, NTP | Tên máy, `/etc/hosts`, múi giờ, bật/tắt NTP, server NTP, chỉnh giờ |
| 6.8 | SSH tunnel | User (sshd) | Kênh `direct-tcpip` | Không gì | Không gì trên server |
| 6.9 | Tường lửa | root | Root shell chung | ufw, firewalld, nftables, iptables | Quy tắc, chính sách, bật/tắt; có **tự hoàn tác sau 60 giây** nếu không xác nhận |
| 6.10 | User & SSH key | root | Root shell chung | passwd, group, kiểu mật khẩu, sudoers, `authorized_keys`, `sshd -T` | Thêm/xoá key, tạo/xoá user, đặt mật khẩu, khoá/mở khoá, cấp/bỏ sudo |

Nguyên tắc chung của các công cụ có sửa đổi:

```mermaid
flowchart LR
  R1["Đọc trạng thái<br/>(script chỉ đọc)"] --> P["Bạn chọn thao tác<br/>giao diện kiểm tra dữ liệu"]
  P --> C["Hộp xác nhận / xem trước<br/>hiện lệnh sẽ chạy"]
  C --> R2["Đọc lại ngay trước khi làm<br/>(mạng, tường lửa, ổ đĩa: so phiên bản,<br/>đổi thì từ chối)"]
  R2 --> X["Chạy script trên server<br/>giá trị đã kiểm tra regex + đặt trong nháy đơn"]
  X --> R3["Đọc lại, hiện trạng thái mới<br/>và output thô"]
```

- Giá trị bạn nhập (tên service, tên user, cổng, IP, tên máy, múi giờ...) được kiểm tra bằng biểu thức chính quy ở **cả giao diện lẫn Go**, rồi đặt vào script trong dấu nháy đơn (`'...'`, nháy đơn bên trong thành `'\''`). Không có giá trị nào của bạn được ghép thẳng vào lệnh.
- Output đọc về có dạng từng mục `@@tên` và phải kết thúc bằng `@@end`; thiếu thì báo "server không trả lời đủ".
- Chạy bằng `LC_ALL=C` để output của lệnh là tiếng Anh, parse được ổn định.

### 6.1. Tổng quan server

Một màn hình xem nhanh sức khoẻ server. **Chỉ đọc, chạy bằng user đăng nhập, không sudo.** Code: [internal/sysinfo/health.go](../internal/sysinfo/health.go), [internal/desktop/sysinfo.go](../internal/desktop/sysinfo.go), `health-dialog` trong app.js.

```mermaid
sequenceDiagram
  autonumber
  participant W as Cửa sổ Tổng quan
  participant G as LawOps (Go)
  participant S as Server (user đăng nhập)
  W->>G: Health(tab)
  G->>S: Phiên exec mới: sh -s (script qua stdin, không PTY)
  S->>S: Đọc hostname, os-release, uname, /proc/uptime, loadavg, cpuinfo, meminfo
  S->>S: Chụp /proc/stat và /proc/*/stat lần 1
  S->>S: sleep 1
  S->>S: Chụp lần 2: tính CPU % và CPU từng tiến trình
  S->>S: df -Pk, df -Pi, /proc/mounts, service lỗi, giờ/NTP, cần reboot?, who
  S-->>G: Các mục @@... rồi @@end (tối đa 30 giây)
  G->>G: Parse, chấm cảnh báo (judge)
  G-->>W: Thẻ CPU/RAM/swap/load/uptime/giờ, bảng ổ đĩa,<br/>top tiến trình, service lỗi, cảnh báo
  opt Tự làm mới (10 giây)
    W->>W: 10 giây sau khi lần đọc trước xong thì đọc lại
  end
```

**Lấy số liệu từ đâu** ([health.go:18-82](../internal/sysinfo/health.go#L18-L82)). Đầu script đặt `export LC_ALL=C` và dùng `timeout 5` cho `df` nếu server có lệnh `timeout`.

| Mục | Lệnh / nguồn trên server |
|---|---|
| Tên máy | `hostname`, không có thì `/proc/sys/kernel/hostname` |
| Hệ điều hành | `PRETTY_NAME` trong `/etc/os-release`; không có thì `/etc/redhat-release`, `/etc/slackware-version`, `/etc/alpine-release` |
| Kernel, uptime, load | `uname -r`, `/proc/uptime`, `/proc/loadavg` |
| CPU | `nproc` (hoặc đếm `processor` trong `/proc/cpuinfo`), tên CPU trong `/proc/cpuinfo`. % CPU = phần không idle/iowait giữa hai lần đọc `/proc/stat` cách nhau 1 giây |
| Top 8 tiến trình theo CPU và theo RAM | `/proc/[0-9]*/stat` đọc hai lần (trước và sau `sleep 1`), lấy chênh lệch tick; với mỗi PID: Uid trong `/proc/PID/status` đổi ra tên bằng `/etc/passwd`, `VmRSS`, `cmdline` (cắt 300 ký tự). % CPU tính theo một nhân, có thể vượt 100 |
| RAM, swap | `/proc/meminfo` (kernel cũ không có MemAvailable thì lấy MemFree + Buffers + Cached) |
| Ổ đĩa | `df -Pk`, `df -Pi`, kiểu filesystem từ `/proc/mounts`. Bỏ filesystem ảo (tmpfs, proc, overlay trừ khi là `/`...), mỗi thiết bị một dòng |
| Service lỗi | systemd: `systemctl --failed --type=service`; OpenRC: `rc-status --crashed`. SysV/runit: không có |
| Giờ và NTP | `timedatectl show`, không có thì `timedatectl status` (systemd cũ như EL7), không có nữa thì múi giờ từ `/etc/localtime`, `/etc/timezone`, đồng bộ từ `chronyc tracking`, `ntpstat` hoặc có tiến trình ntpd/chronyd; giờ server `date +%s` |
| Cần khởi động lại | `/var/run/reboot-required`, `/run/reboot-required` (Debian/Ubuntu), `/run/reboot-needed` (SUSE), `needs-restarting -r` (họ RHEL), hoặc kernel đang chạy không còn thư mục module (kiểu Arch) |
| Phiên đăng nhập | `who \| wc -l` |

**Cảnh báo** (lỗi xếp trước):

| Điều kiện | Mức |
|---|---|
| Ổ đĩa hoặc inode dùng ≥ 80% / ≥ 90% | cảnh báo / lỗi |
| RAM còn trống < 15% / < 5% | cảnh báo / lỗi |
| Swap dùng ≥ 50% / ≥ 80% | cảnh báo / lỗi |
| Load 5 phút > số CPU / > 2 × số CPU | cảnh báo / lỗi |
| Có service lỗi | lỗi |
| Đồng hồ chưa đồng bộ NTP, hoặc NTP đang tắt | cảnh báo |
| Cần khởi động lại | cảnh báo |
| Giờ server lệch máy bạn ≥ 30 giây (giao diện tự so) | cảnh báo |

- Mỗi service lỗi có nút "Xem service & log": mở công cụ 6.2 với đúng service đó (lúc này mới cần sudo).
- Không ghi gì trên server. Mỗi lần đọc mất ít nhất 1 giây vì phải lấy mẫu CPU.

### 6.2. Service & log

Xem danh sách service, chi tiết, log, và start/stop/restart/reload/enable/disable. Chạy bằng **root shell chung** (mục 4). Code: [internal/sysinfo/services.go](../internal/sysinfo/services.go), [internal/desktop/sysinfo.go](../internal/desktop/sysinfo.go), `svc-dialog` trong app.js.

```mermaid
flowchart TD
  O["Mở Service & log"] --> RS["Root shell của tab<br/>(hỏi mật khẩu sudo nếu cần)"]
  RS --> I{"svcLib: nhận ra hệ thống init"}
  I -->|"/run/systemd/system + systemctl"| SD["systemd"]
  I -->|"rc-service + /etc/init.d"| OR["OpenRC"]
  I -->|"sv + thư mục service"| RU["runit"]
  I -->|"/etc/slackware-version"| SL["Slackware rc.d"]
  I -->|"/etc/init.d"| SV["SysV"]
  I -->|"không có"| NO["Báo: không nhận ra hệ thống init"]
  SD & OR & RU & SL & SV --> L["Danh sách: tên, trạng thái, tự bật khi khởi động, mô tả<br/>lọc Tất cả / Đang chạy / Lỗi / Đã dừng / Tự bật"]
  L --> D["Chọn một service: chi tiết + unit file + log"]
  D --> A{"Bấm thao tác"}
  A --> CF["Hộp xác nhận: Chạy systemctl ... trên server<br/>+ cảnh báo thêm nếu là SSH, mạng, container, Proxmox/Ceph"]
  CF --> X["Script: svcLib + svc_act thao tác"]
  X --> RD["Đọc lại chi tiết, cập nhật dòng trong danh sách, tải lại log"]
```

Mỗi script gửi đi là toàn bộ thư viện `svcLib` (khoảng 120 dòng shell, gửi lại mỗi lần) cộng một lời gọi hàm. Đầu thư viện: `export LC_ALL=C SYSTEMD_COLORS=0 SYSTEMD_PAGER=`, và `timeout 10` cho các lệnh có thể treo.

**Đọc danh sách**

| Init | Lệnh |
|---|---|
| systemd | `systemctl list-units --type=service --all --no-legend --no-pager --plain` (bản cũ không có `--plain` thì bỏ) và `systemctl list-unit-files --type=service`. Gộp lại: unit cài nhưng chưa nạp thì hiện là dừng hoặc masked; bỏ unit "not-found" đã dừng; không liệt kê template `*@.service` |
| OpenRC | File thực thi trong `/etc/init.d` (trừ README, rc, functions, `*.sh`...), trạng thái `rc-service X status`, tự bật theo `rc-update show -v` |
| runit | Thư mục trong `/etc/sv` hoặc `/etc/runit/sv`, trạng thái `sv status`, tự bật nếu có link trong thư mục service đang chạy |
| SysV | Script trong `/etc/init.d`, trạng thái theo mã thoát của `X status` (chỉ khi script có hỗ trợ), tự bật nếu có `/etc/rc<runlevel>.d/S??X` |
| Slackware | `/etc/rc.d/rc.*`, chạy hay không theo file pid / `pidof`, tự bật theo bit thực thi |

**Chi tiết**: systemd dùng `systemctl show <unit> -p Id,Description,LoadState,ActiveState,SubState,UnitFileState,FragmentPath,MainPID,ActiveEnterTimestamp,ExecMainStartTimestamp,MemoryCurrent,TasksCurrent,NRestarts,Result` và `systemctl cat` (unit file + drop-in). Init khác: output `status` của chính nó, nội dung script, cộng `/etc/conf.d/X`, `/etc/default/X`, `/etc/sysconfig/X`.

**Log**

- systemd: `journalctl --no-pager -o short-iso --show-cursor -u <unit> [-p warning|-p err] -n <N> [--since ...]`. Chạy bằng root nên đọc được toàn bộ journal. "Theo dõi" dùng `--after-cursor=<cursor>`: đọc lần đầu sau 1 giây rồi 2 giây một lần, chỉ lấy dòng mới, giữ tối đa 20 000 dòng.
- Không có journal: tìm file `/var/log/<tên>/current`, `/var/log/<tên>.log`, `/var/log/<tên>/error.log`, `/var/log/<tên>/<tên>.log`; không có thì lọc `/var/log/messages` hoặc `/var/log/syslog` theo tên service. Lọc mức bằng `grep -i -E 'warn|err|fail|crit|fatal|emerg|alert|panic'`. Theo dõi bằng vị trí byte trong file (`tail -c +<vị trí>`).
- Kiểm tra đầu vào: số dòng ≤ 20 000, mức chỉ `warning` hoặc `err`, khoảng thời gian chỉ 5 giá trị cố định, cursor chỉ gồm ký tự an toàn.
- "Lưu log" ghi ra máy bạn qua hộp Save (mặc định `Downloads`). "Chép" vào clipboard.

**Thao tác** (chỉ 6 thao tác này; không có mask, unmask, daemon-reload):

| Init | enable | disable | start / stop / restart / reload |
|---|---|---|---|
| systemd | `systemctl enable --no-ask-password <unit>` (không `--now`: chỉ bật khi khởi động, không start) | `systemctl disable --no-ask-password <unit>` (không stop) | `systemctl <thao tác> --no-ask-password <unit>` |
| OpenRC | `rc-update add X default` | `rc-update del X <runlevel>` cho mọi runlevel đang có nó | `rc-service X <thao tác>` |
| runit | `ln -s /etc/sv/X <thư mục service>/X` | `rm` link đó (không xoá nếu là thư mục thật) | `sv <thao tác> <thư mục service>/X`, chỉ khi đã bật |
| SysV | `update-rc.d X defaults` + `enable`, hoặc `chkconfig --add X` + `on` | `update-rc.d X disable` hoặc `chkconfig X off` | `service X <thao tác>` hoặc `/etc/init.d/X <thao tác>` |
| Slackware | `chmod +x /etc/rc.d/rc.X` | `chmod -x` | `sh /etc/rc.d/rc.X <thao tác>` |

- Với init không phải systemd, start/stop/restart/reload chạy qua hàm `quiet()`: output ghi vào một file `mktemp`, stdin là `/dev/null`, rồi in ra và xoá file. Mục đích: daemon chạy nền không giữ output của root shell chung.
- Nút hiện theo trạng thái: masked thì không có nút; đang chạy: Restart, Reload, Stop; đã dừng: Start (và Restart nếu lỗi); Enable hoặc Disable tuỳ trạng thái tự bật.
- **Mọi thao tác đều có hộp xác nhận.** Với ssh/sshd/dropbear, networking/NetworkManager/systemd-networkd/resolved, docker/containerd/podman/crio/kubelet, corosync/pve-*/ceph*, hộp xác nhận có thêm cảnh báo rủi ro cho stop, restart, disable, reload. **Không có thao tác nào bị cấm**: bạn vẫn có thể stop sshd nếu xác nhận.
- Sau thao tác: đọc lại chi tiết service và hiện output. Lưu ý lỗi đã biết ở mục 14.1: hiện tại app luôn coi thao tác là thành công ("Đã restart X."), nên hãy nhìn trạng thái đọc lại và log.

### 6.3. Cấu hình mạng

Xem và sửa card mạng của server: IP tĩnh hoặc DHCP (IPv4, IPv6), gateway, DNS, tên miền tìm kiếm, MTU, route tĩnh, và tạo, sửa, xoá bond, VLAN, bridge. Chạy bằng root shell chung của tab (mục 4). Không cài gì lên server: script đi qua stdin của shell.

Code: [internal/netcfg/](../internal/netcfg/) (đọc, lập kế hoạch, sinh script cho từng backend), [internal/desktop/net.go](../internal/desktop/net.go), giao diện `net-dialog` và `net-review` trong [app.js](../cmd/lawops-gui/frontend/app.js).

```mermaid
flowchart TD
  A["Mở công cụ Cấu hình mạng"] --> B["Root shell của tab<br/>sudo -S, hỏi mật khẩu một lần"]
  B --> C["GatherScript: ip -j link/addr hoặc /sys/class/net,<br/>đọc file cấu hình (base64), nmcli"]
  C --> D{"Nhận ra chương trình<br/>quản lý mạng?"}
  D -->|"netplan, NetworkManager, systemd-networkd,<br/>ifupdown/ifupdown2, network-scripts, wicked"| E["Danh sách card + form sửa"]
  D -->|"không"| V["Chỉ xem, có ghi chú lý do"]
  E --> F["Sửa card, tạo bond / VLAN / bridge"]
  F --> G["NetPreview: kiểm tra hợp lệ, lập kế hoạch:<br/>diff từng file + lệnh sẽ chạy + cảnh báo SSH"]
  G --> H["Hộp xem trước: Quay lại / Áp dụng"]
  H -->|"Áp dụng"| I["NetApply: đọc lại cấu hình, so phiên bản"]
  I -->|"server vừa bị sửa"| R["Từ chối, tải lại để xem lại"]
  I -->|"khớp"| J["Gửi file mới + bản cũ vào /tmp/netcfg.XXXXXXXX<br/>chạy run.sh bằng setsid"]
  J --> K["Pre, ghi file, Verify"]
  K -->|"Verify lỗi"| L["Ghi lại file cũ + Undo, báo lỗi"]
  K -->|"Verify qua"| M["Post: netplan apply / nmcli up / ifup /<br/>ifreload -a / wicked ifreload ..."]
  M -->|"một lệnh lỗi"| N["Dừng ở đó, báo lỗi<br/>file mới vẫn giữ"]
  M -->|"tất cả qua"| O["NETCFG-OK, đọc lại và hiện cấu hình mới"]
  J -.->|"mất kết nối giữa chừng"| P["run.sh vẫn chạy nốt trên server<br/>app báo: nếu IP đã đổi thì kết nối bằng IP mới"]
```

#### 6.3.1. Đọc cấu hình (GatherScript)

Cùng một script chạy khi mở công cụ, khi bấm tải lại, đầu mỗi lần áp dụng và ngay sau khi áp dụng ([gather.go:25-94](../internal/netcfg/gather.go#L25-L94)). Nó chỉ đọc, trừ một việc dọn dẹp: xoá thư mục tạm `/tmp/netcfg.*` cũ hơn 10 phút (do lần áp dụng trước bị đứt kết nối để lại).

| Phần | Lấy từ đâu trên server |
|---|---|
| Tên hệ điều hành | `/etc/os-release` (`PRETTY_NAME`), hoặc `/etc/slackware-version`, `/etc/gentoo-release` |
| Card mạng, địa chỉ | `ip -j -d link show`, `ip -j addr show`. Nếu `ip` không có JSON (BusyBox, CentOS 7): đọc `/sys/class/net/*` (ifindex, type, mtu, operstate, address, carrier, master, bonding/mode, bridge), `/proc/net/vlan/config`, `ip -d -o link show`, `ip -o addr show` rồi đổi về cùng dạng |
| Tốc độ, Wi-Fi, card thật | `/sys/class/net/<card>/speed`, thư mục `wireless`, `device` |
| Chương trình có trên máy | `command -v` cho netplan, nmcli, ifup, ifreload, ifquery, networkctl, wicked, netctl, connmanctl, dhcpcd; tiến trình đang chạy (dhcpcd, dhclient, udhcpc, connmand, iwd) qua `/proc/*/comm`; `systemctl is-active NetworkManager` và `systemd-networkd`; phiên bản systemd qua `networkctl --version`; lệnh `ip`/`ifconfig`/`route` trong `/etc/rc.local` |
| Nội dung file cấu hình (kèm quyền, mã hoá base64) | `/etc/netplan/*.yaml|*.yml`; `/etc/network/interfaces` và `/etc/network/interfaces.d/*`; `.network`/`.netdev` trong `/etc/systemd/network`, `/run/systemd/network`, `/usr/local/lib/systemd/network`, `/usr/lib/systemd/network`, `/lib/systemd/network`; `/etc/sysconfig/network-scripts/ifcfg-*`, `route-*`, `route6-*`; `/etc/sysconfig/network`, `/etc/sysconfig/network/ifcfg-*`, `ifroute-*`, `routes`, `config` |
| Kết nối NetworkManager | `nmcli -t -f UUID connection show` rồi `nmcli -t connection show <uuid>` cho từng kết nối (không đọc thẳng file keyfile) |
| Card đang giữ SSH | Shell ghi lại `$SSH_CONNECTION` trước khi sudo (sudo xoá biến này). Trường thứ 3 (IP của server) được dò trong địa chỉ các card; nếu server nằm sau NAT thì không dò được và sẽ không có cảnh báo SSH |
| Phiên bản cấu hình | sha256 của mọi file đã đọc (đường dẫn, quyền, nội dung) cộng dòng nmcli, lấy 16 ký tự hex. Dùng để phát hiện server bị sửa trong lúc bạn đang chỉnh |

Phân loại card: loopback; bond (kèm mode); VLAN ("VLAN <id> trên <card cha>"); bridge (bridge tên kiểu `docker0`, `br-<12 hex>`, `virbr0`, `cni0`, `lxcbr0`, `lxdbr0`, `podman0`, `cali*`, `flannel*`, `kube-*` bị xếp vào "khác: bridge của docker/VM"); Wi-Fi; `dummy`; card thật (có `/sys/class/net/X/device`); còn lại (veth, tun...) là "khác". Chỉ địa chỉ `scope global` được giữ; cờ `dynamic` nghĩa là đang lấy bằng DHCP.

#### 6.3.2. Nhận ra chương trình quản lý mạng (backend)

Lấy cái khớp đầu tiên ([gather.go:220-276](../internal/netcfg/gather.go#L220-L276)):

1. **netplan**: có lệnh `netplan` và YAML có định nghĩa card, trừ khi YAML ghi `renderer: NetworkManager` và NM đang chạy.
2. **NetworkManager**: `systemctl is-active NetworkManager` và có `nmcli`.
3. **systemd-networkd**: networkd đang chạy và có file trong `/etc/systemd/network/`, hoặc `/etc/network/interfaces` không có hay chỉ có `lo` và không có netplan.
4. **ifupdown**: có `/etc/network/interfaces` và lệnh `ifup`. Có `ifreload` thì là **ifupdown2** (Proxmox).
5. **network-scripts (ifcfg)**: `/etc/sysconfig/network-scripts/ifup-eth` chạy được và có `ifup`.
6. **wicked** (SUSE): có lệnh `wicked`.
7. Có netplan nhưng chưa định nghĩa card: dùng netplan, card mới ghi vào `/etc/netplan/01-network.yaml`.
8. Chỉ có networkd đang chạy: dùng networkd.
9. Còn lại: **chỉ xem**, kèm ghi chú tìm thấy gì: netifrc (Gentoo), rc.inet1 (Slackware), netctl, ConnMan, `/etc/network/interfaces` mà không có `ifup`, file ifcfg mà không có network-scripts/wicked, NetworkManager cài mà không chạy, file networkd mà networkd không chạy, lệnh mạng trong `/etc/rc.local`, dhcpcd, dhclient/udhcpc chạy riêng.

| Hệ điều hành | Backend thường gặp |
|---|---|
| Ubuntu | netplan (có thể cảnh báo cloud-init); nếu netplan giao cho NetworkManager và NM đang chạy thì dùng NM |
| RHEL, Rocky, Alma 8-9, Fedora | NetworkManager, chỉ qua `nmcli` |
| CentOS/RHEL 7 không dùng NM | network-scripts; `ip` không có JSON nên đọc từ `/sys` |
| Debian, Devuan | ifupdown; networkd nếu nó đang chạy và `interfaces` chỉ có `lo` |
| Proxmox VE | ifupdown2 (`ifreload -a`) |
| Alpine | `/etc/network/interfaces`; BusyBox `ifup` nên kiểm tra bằng `ifup -n -a`, địa chỉ ghi dạng `address` + `netmask` |
| openSUSE, SLES | wicked (trừ khi NM đang chạy) |
| Arch | networkd nếu đang chạy; netctl thì chỉ xem |
| Gentoo, Slackware, ConnMan, dhcpcd, rc.local | chỉ xem |

#### 6.3.3. Những gì sửa được

- Loại card công cụ cấu hình: ethernet, bond, VLAN, bridge. Chỉ bond, VLAN, bridge được tạo mới hoặc xoá; card thật không xoá được.
- IP: DHCP4, DHCP6 (SLAAC/DHCPv6), nhiều địa chỉ tĩnh (CIDR, cả IPv4 và IPv6), gateway IPv4/IPv6, DNS, search, MTU (68-65535), route tĩnh (đích, qua, metric). Route mặc định phải nhập ở ô gateway.
- Bond: thành viên (phải là ethernet), mode (balance-rr, active-backup, balance-xor, broadcast, 802.3ad, balance-tlb, balance-alb), miimon, LACP rate, hash policy, primary, up/down delay (bội số của miimon), min_links, fail_over_mac. Đổi mode thì các tuỳ chọn mode mới không dùng bị xoá khỏi file.
- VLAN: card cha (ethernet, bond hoặc bridge, không thuộc bond/bridge khác), ID 1-4094. Bridge: thành viên, STP.
- "Tắt card": tắt ngay và không bật lại sau khi khởi động lại.
- Một card chỉ thuộc một bond/bridge; card thành viên không có IP riêng (tích chọn thành viên thì IP của card đó bị xoá, có thông báo).
- Những gì công cụ không quản lý được giữ nguyên và liệt kê ở cuối form ("Giữ nguyên, công cụ không sửa: ..."): route nâng cao, match, HWADDR, tuỳ chọn bond lạ, file chỉ đọc...

#### 6.3.4. Lập kế hoạch và xem trước

- Chuẩn hoá dữ liệu, kiểm tra hợp lệ, rồi backend sinh ra: danh sách file cần tạo/sửa/xoá (nội dung mới), lệnh Pre, Verify, Undo, Post.
- **Cảnh báo SSH** (đứng đầu danh sách, chữ đỏ): tắt card đang giữ SSH ("kết nối sẽ mất ngay khi áp dụng và chỉ bật lại được từ console của máy"); hoặc đụng tới cấu hình card đó ("nếu cấu hình sai, kết nối sẽ mất"). Cảnh báo **không chặn**: nút "Áp dụng" chỉ chuyển sang màu đỏ.
- Hộp xem trước hiện từng file ("Tạo file X" / "Sửa file X" / "Xoá file X") với diff từng dòng, rồi "Lệnh sẽ chạy (bằng root)": Pre, "(ghi các file trên)", Verify, Post.

#### 6.3.5. Áp dụng: giống nhau cho mọi backend

1. Đọc lại cấu hình. Nếu phiên bản khác lúc bạn mở (ai đó vừa sửa), từ chối: "cấu hình mạng trên server vừa thay đổi; đã tải lại, hãy xem và sửa lại".
2. Gửi script này vào root shell ([plan.go:252-327](../internal/netcfg/plan.go#L252-L327)):

```sh
d=$(mktemp -d /tmp/netcfg.XXXXXXXX) || exit 1
printf %s <base64 nội dung mới> | base64 -d > "$d/f<i>" || exit 1   # mỗi file sẽ ghi
printf %s <base64 nội dung cũ>  | base64 -d > "$d/o<i>" || exit 1   # bản cũ của file đó
printf %s <base64 run.sh>      | base64 -d > "$d/run.sh" || exit 1
setsid sh "$d/run.sh" "$d" > "$d/out" 2>&1 < /dev/null &   # tách khỏi phiên SSH
wait $!
cat "$d/out"
rm -rf "$d"
```

3. `run.sh` làm theo thứ tự:

```sh
fail() { echo "NETCFG-ERR $*"; exit 1; }
<lệnh Pre>
restore() { <xoá file mới tạo>; <chép bản cũ đè lại>; <lệnh Undo>; }
rm -f <file cần xoá>
cat "$d/f<i>" > <file>        # ghi đè tại chỗ: giữ inode, chủ sở hữu, nhãn SELinux
chmod <mode> <file>           # khi backend yêu cầu
<Verify> || { restore; fail 'cấu hình mới không hợp lệ, đã trả lại file cũ'; }
<Post>   || fail 'lệnh lỗi: ...'   # lệnh lỗi đầu tiên dừng các lệnh sau
echo NETCFG-OK
```

4. Thành công thì đọc lại cấu hình và báo "Đã áp dụng cấu hình mạng".

Lưu ý về an toàn (đúng theo code hiện tại):

- **Không có hẹn giờ tự hoàn tác và không có bước "giữ thay đổi?"** như công cụ Tường lửa. Lớp bảo vệ là: hộp xem trước, cảnh báo SSH, kiểm tra phiên bản, và bước Verify.
- File cũ chỉ được trả lại khi **Verify** lỗi. Nếu Verify qua mà lệnh Post lỗi (ví dụ `netplan apply`, `ifup`), file mới vẫn ở đó và các lệnh Post sau bị bỏ.
- Không để lại bản sao lưu: bản cũ chỉ nằm trong `/tmp/netcfg.*` trong lúc áp dụng.
- Mất kết nối giữa chừng (ví dụ vì đổi IP): `run.sh` chạy dưới `setsid` nên vẫn chạy nốt trên server. App đóng cửa sổ và báo: "Mất kết nối trong lúc áp dụng. Thay đổi vẫn chạy tiếp trên server; nếu IP đã đổi, hãy kết nối lại bằng IP mới."

#### 6.3.6. File và lệnh theo từng backend

| Backend | File ghi | Verify | Lệnh áp dụng (Post) |
|---|---|---|---|
| netplan | File YAML đầu tiên định nghĩa card đó (key trùng ở file sau bị xoá); card mới vào file đầu có `network:` hoặc `/etc/netplan/01-network.yaml`. Mọi file netplan ghi xong được `chmod 600` | `netplan generate` | `ip link delete <bond/vlan>` nếu phải tạo lại, `ip link set dev <m> nomaster` cho thành viên rời đi, `ip link delete <card bị xoá>`, **`netplan apply`**, rồi `ip link set dev ... type bridge stp_state 0/1`, `ip link set dev X down/up` |
| NetworkManager | Không ghi file | Không có | `nmcli connection delete <uuid>`; `nmcli connection modify <uuid> <thuộc tính>`; `nmcli connection add type ethernet/bond/vlan/bridge con-name <tên> ifname <tên> ...`; thành viên: `nmcli connection add type ethernet con-name <master>-port-<m> ifname <m> master <master> slave-type bond/bridge`; `nmcli connection up ...`; tắt card: `nmcli device disconnect <card>` |
| systemd-networkd | Sửa từng key trong `.network`/`.netdev`, giữ chú thích. Cấu hình dùng chung (vd `Name=en*`) hoặc nằm ngoài `/etc` thì tạo file riêng `/etc/systemd/network/{10,05,01,00}-<card>.network` xếp trước file cũ. Card ảo mới: `/etc/systemd/network/10-<card>.netdev`. Tắt card: `[Link] ActivationPolicy=down` (cần systemd 248 trở lên) | `networkctl reload` (lệnh này đã khiến networkd đọc file mới) | `systemctl restart systemd-networkd` nếu phải tạo lại bond/VLAN, còn lại `networkctl reconfigure <card>`; rồi `ip link set ...`, `ip link delete <card bị xoá>` |
| ifupdown (Debian, Alpine) | `/etc/network/interfaces` và mọi file trong `interfaces.d/`; khối không đổi giữ nguyên từng dòng. Route ghi thành cặp `post-up ip route add ...` / `pre-down ip route del ... \|\| true`. Tắt card = bỏ tên khỏi dòng `auto` | `ifquery -a`, hoặc `ifup -n -a` với BusyBox | Pre: `ifdown <card đổi/xoá>` (Undo: `ifup`). Post: `ip link delete <card bị xoá>`, `ifup <card>`, `ifdown X` + `ip link set dev X down` cho card tắt |
| ifupdown2 (Proxmox) | Như trên, cho phép nhiều địa chỉ | `ifquery -a` | `ip link delete <bond/vlan tạo lại>`, **`ifreload -a`**, `ip link delete <card bị xoá>`, tắt card |
| network-scripts (RHEL/CentOS 7) | `/etc/sysconfig/network-scripts/ifcfg-<card>`, `route-<card>`, `route6-<card>` (bỏ qua file alias và file sao lưu) | `sh -n <file ifcfg>` (chỉ kiểm tra cú pháp) | Pre: `ifdown <card>`, `ip link delete <bond/vlan>` nếu cần (Undo: `ifup`). Post: `ip link delete`, `ifup <card>`, tắt card |
| wicked (SUSE) | `/etc/sysconfig/network/ifcfg-<card>`, `ifroute-<card>`, và file chung `routes`. DNS là của cả máy (`NETCONFIG_DNS_STATIC_SERVERS`) nên công cụ không sửa và từ chối DNS theo card | `wicked show-config all` không báo lỗi cho file vừa ghi | `wicked ifreload <card>`, `ip link delete <card bị xoá>`, `wicked ifdown X` + `ip link set dev X down` |

Ubuntu có cloud-init: nếu file netplan do cloud-init tạo, bản xem trước cảnh báo rằng cloud-init có thể ghi đè sau khi khởi động lại, và gợi ý tạo `/etc/cloud/cloud.cfg.d/99-disable-network-config.cfg` với `network: {config: disabled}`. Công cụ không tự tạo file đó.

Dấu vết trên server: chỉ các file cấu hình đã sửa/tạo (hoặc thay đổi trong NetworkManager), và thư mục tạm `/tmp/netcfg.*` lúc áp dụng. Không có chữ "lawops" nào được ghi lên server.

### 6.4. Kiểm tra mạng (chạy từ server)

Chạy các phép kiểm tra **từ phía server** (không phải từ máy Windows): ping, cổng TCP, phân giải tên, web HTTP/HTTPS kèm chứng chỉ, traceroute, định tuyến, cổng đang mở trên server.

Code: [internal/sysinfo/netcheck.go](../internal/sysinfo/netcheck.go), [internal/desktop/netcheck.go](../internal/desktop/netcheck.go), giao diện `nc-dialog`.

```mermaid
sequenceDiagram
  autonumber
  participant U as Bạn
  participant UI as Cửa sổ Kiểm tra mạng
  participant Go as LawOps (Go)
  participant S as Server
  U->>UI: Chọn loại, nhập host / cổng / URL, bấm Kiểm tra
  UI->>Go: NetCheckStart(tab, check, sudo)
  Go->>Go: Kiểm tra đầu vào (host, cổng, URL) rồi dựng script
  Go->>S: Phiên SSH mới: sh -c 'exec bash -s' hoặc 'exec sh -s'<br/>(sudo -S chỉ cho loại Cổng đang mở)
  Go->>S: Gửi script qua stdin
  loop Mỗi 100 ms
    S-->>Go: Kết quả từng phần
    Go-->>UI: sự kiện run:out
  end
  S-->>Go: Mã thoát
  Go-->>UI: run:end (OK / Lỗi mã N / Đã dừng)
  Note over UI: Lưu 20 lần kiểm tra gần nhất trong bộ nhớ,<br/>không ghi đĩa, không ghi lên server
```

- Mỗi lần kiểm tra là **một phiên SSH riêng** trên kết nối của tab, chạy bằng user đăng nhập, không dùng root shell chung. Riêng "Cổng đang mở" có ô sudo để thấy tên tiến trình; mật khẩu sudo chỉ dùng cho lần chạy đó.
- Đầu vào được kiểm tra chặt trước khi đưa vào script: host là IP hoặc tên hợp lệ (chặn `-` ở đầu, dấu cách, `;`, `$(...)`, dấu nháy); cổng dạng `22`, `80,443`, `8000-8010`, tối đa 32 cổng; URL phải là `http(s)://`, tối đa 2000 ký tự. Giá trị được đặt trong dấu nháy shell.
- Nút "Dừng" giết cả cây tiến trình của lần chạy (TERM, 2 giây sau KILL). Đóng cửa sổ cũng dừng lần chạy đang dở.
- Không ghi gì lên server.

| Loại | Lệnh chạy trên server (theo thứ tự thử) |
|---|---|
| Ping | `ping -c 4 -W 2 <host>`; IPv6 lỗi thì `ping6 -c 4 <host>`. Lỗi thì gợi ý ICMP có thể bị chặn |
| Phân giải tên (DNS) | Đọc `nameserver/search/domain/options` trong `/etc/resolv.conf`; `resolvectl status` (DNS hiện dùng); `getent ahosts <host>`; rồi `dig +noall +answer <host> A <host> AAAA` (hoặc `dig -x` cho IP), không có thì `host`, rồi `nslookup` |
| Cổng TCP | Có bash và `timeout`: `timeout 5 bash -c 'exec 3<>"/dev/tcp/$0/$1"' <host> <cổng>`; không thì `nc -z -w 5`; không thì `curl telnet://host:cổng`. Kết quả từng cổng: MỞ / KHÔNG TRẢ LỜI sau 5 giây (thường do firewall chặn) / ĐÓNG kèm lý do |
| Web (HTTP/HTTPS) | `curl -sS -o /dev/null -L --max-redirs 5 -m 30 -w '<mã HTTP, URL cuối, IP:cổng, thời gian DNS/kết nối/TLS/byte đầu/tổng, dung lượng, tốc độ>'`, rồi `curl -sS -I -L` lấy header (60 dòng đầu); không có curl thì `wget -S --spider -T 30`. Với https và có openssl: `openssl s_client -servername ... -connect host:cổng` rồi `openssl x509` hiện subject, issuer, hạn dùng, tên trong chứng chỉ, cảnh báo nếu hết hạn trong 14 ngày, và kết quả xác minh |
| Traceroute | `traceroute -n -w 2 -q 1 -m 20`, không có thì `tracepath -n -m 20`, rồi `mtr -n -r -c 1` |
| Định tuyến | Có đích: `getent ahosts` lấy IP rồi `ip route get <IP>`. Bảng route: `ip -4 route show` (hoặc `route -n`, `netstat -rn`), `ip -6 route show` (bỏ dòng fe80, multicast...), `ip rule show` khi có hơn 3 rule |
| Cổng đang mở trên server | `ss -tulnp` (không quyền thì `ss -tuln`), không có `ss` thì `netstat -tulnp` / `netstat -tuln` |

Thiếu công cụ nào thì báo rõ và thoát mã 127.

### 6.5. Chạy lệnh trên nhiều server

Gõ một lệnh hoặc script, chọn các tab đang kết nối, chạy song song, xem output từng server. Code: [internal/desktop/run.go](../internal/desktop/run.go), [internal/store/scripts.go](../internal/store/scripts.go), `run-dialog` trong app.js.

```mermaid
sequenceDiagram
  autonumber
  participant U as Bạn
  participant W as Cửa sổ Chạy lệnh
  participant G as LawOps (Go)
  participant A as Server A
  participant B as Server B
  U->>W: Tích server, gõ script, (tuỳ chọn) tích Chạy bằng sudo, Ctrl+Enter
  W->>U: Xác nhận nếu hơn 1 server hoặc có sudo:<br/>Chạy trên N server, bằng sudo (quyền root): tên...
  W->>G: RunStart(tabs, script, sudo)
  G->>G: Kiểm tra: 1-100 tab, đều đang kết nối, script ≤ 256 KiB, CRLF thành LF
  par Mỗi server một goroutine, cùng lúc
    G->>A: Phiên exec mới trên kết nối của tab: bash -s (hoặc sh -s)
    G->>A: Gửi runWrap + script qua stdin
    A-->>G: Output (gộp stderr) gom 100 ms hoặc 64 KiB một lần
    G-->>W: run:out
    A-->>G: Thoát với mã của script
    G-->>W: run:end (OK / Lỗi mã N / Đã dừng / Không chạy được)
  and
    G->>B: Như trên
    opt sudo cần mật khẩu (hỏi một lần cho cả lượt)
      B-->>G: SUDO-PASSWORD:
      G-->>U: Hỏi mật khẩu sudo, dùng cho cả N server rồi bỏ
      U-->>G: Mật khẩu
      G->>B: Mật khẩu vào stdin của sudo
    end
    B-->>G: Output, mã thoát
  end
  G-->>W: run:done
```

**Lệnh mở phiên** ([run.go:201-212](../internal/desktop/run.go#L201-L212)):

```sh
# user thường
sh -c 'if command -v bash >/dev/null 2>&1; then exec bash -s 2>&1; fi; exec sh -s 2>&1'
# có tích sudo
sh -c 'if [ "$(id -u)" = 0 ]; then echo RUN-READY >&2; <như trên>; fi;
       LC_ALL=C exec sudo -S -p SUDO-PASSWORD: sh -c "echo RUN-READY >&2; unset LC_ALL; <như trên>"'
```

Đi qua `sh -c` nên login shell của bạn là csh hay fish cũng không sao. Có bash thì dùng bash, không thì sh.

**Script được bọc trong `runWrap`** (gửi qua stdin, không ghi file nào lên server):

```sh
{
exec 3<&0                      # giữ stdin của phiên làm kênh "dừng"
(
<script của bạn>
) </dev/null 3<&- &            # script chạy nền, stdin là /dev/null (không có TTY)
_rp=$!
# _rk: tìm con của một PID qua /proc/*/stat; _rt: cả cây tiến trình
( if read _rx; then            # có một dòng gửi tới = lệnh "dừng"
    _ra=$(_rt "$_rp"); kill -TERM $_ra; ( sleep 2; kill -KILL $_ra ) &
  fi ) <&3 3<&- >/dev/null 2>&1 &
_rw=$!
exec 3<&-
wait "$_rp"; _rc=$?
kill "$_rw"
exit "$_rc"
}
```

- Script không có TTY và stdin là `/dev/null`: lệnh hỏi `Y/n` sẽ không chờ được, phải thêm `-y`.
- **Dừng**: app gửi một dòng trống vào stdin của mọi phiên. Tiến trình canh đọc được dòng đó, tìm cả cây tiến trình con qua `/proc/*/stat`, gửi TERM, 2 giây sau KILL. App cũng huỷ các server còn đang chờ sudo. Đóng tab thì đóng luôn phiên.
- **Mã thoát** của phiên là mã của script: 0 là OK; khác 0 là "Lỗi (mã N)", kèm "dừng bởi tín hiệu X" nếu bị giết; lỗi khác là "mất kết nối tới server".
- **Output**: stdout và stderr gộp, tối đa 4 MiB mỗi server được gửi lên giao diện (phần sau chỉ đếm số byte bỏ). Giao diện bỏ mã màu ANSI, gộp dòng tiến độ `\r`, giữ 2 triệu ký tự cuối mỗi server. Hơn 3 server thì server OK tự thu gọn; có nút "Chỉ hiện server lỗi".
- **Sudo dùng chung trong một lượt**: hỏi một lần, ở server đầu tiên cần. Nếu sai trước khi có server nào nhận thì hỏi lại; khi đã đúng ở một server, server khác từ chối thì chỉ server đó lỗi ("mật khẩu trên server này khác?"). Huỷ hộp mật khẩu thì các server còn lại thành "Đã dừng". Mật khẩu chỉ sống trong lượt chạy, không ghi đâu cả. Chỉ hỗ trợ sudo (không doas).
- Không có giới hạn thời gian tổng: script chạy tới khi xong hoặc bạn bấm Dừng.

**Script đã lưu**: `%AppData%\lawops\scripts.json`, chỉ trên máy bạn. Mỗi script: tên (1-100 ký tự, không trùng không phân biệt hoa thường; lưu trùng tên thì hỏi "Ghi đè script?"), nội dung (≤ 256 KiB), có dùng sudo mặc định không.

**Lưu kết quả**: hộp Save, mặc định `Downloads\ket-qua-YYYYMMDD-HHMM.txt` (giờ UTC). Nội dung: script dạng dòng `#`, rồi mỗi server một khối `===== tên (địa chỉ) — trạng thái =====` và output thuần chữ.

### 6.6. Ổ đĩa & LVM

Xem ổ đĩa, phân vùng, LVM, RAID, filesystem, và **chỉ nới rộng** (sau khi bạn tăng dung lượng đĩa máy ảo, hoặc VG còn chỗ). Công cụ **không bao giờ** tạo, format, mount, xoá hay thu nhỏ gì. Chạy bằng root shell chung. Code: [internal/sysinfo/disk.go](../internal/sysinfo/disk.go), [internal/sysinfo/disk_plan.go](../internal/sysinfo/disk_plan.go), [internal/desktop/disk.go](../internal/desktop/disk.go), `disk-dialog` và `disk-grow`.

```mermaid
flowchart TD
  O["Mở Ổ đĩa & LVM"] --> R["DiskScript (root, chỉ đọc)"]
  R --> V["Danh sách: Ổ đĩa / LVM / Khác<br/>chi tiết, chỗ trống sau phân vùng"]
  V -->|"Quét lại dung lượng"| RS["Ghi vào sysfs để kernel đọc lại cỡ đĩa<br/>rồi đọc lại"]
  V -->|"Nới rộng..."| PL["DiskPlan: đọc lại, lập kế hoạch<br/>LV / PV / phân vùng / cả đĩa"]
  PL -->|"không làm được"| E["Báo lý do (thin LV, LUKS, RAID md,<br/>MBR logical, thiếu công cụ + tên gói)"]
  PL --> G["Hộp Nới rộng: max hoặc +N GB,<br/>danh sách lệnh, lời khuyên sao lưu/snapshot"]
  G -->|"Chạy N lệnh"| S0["Bước 0: đọc lại, so phiên bản<br/>khác thì dừng, chưa chạy gì"]
  S0 --> S1["growpart đĩa số-phân-vùng"]
  S1 --> S2["pvresize /dev/..."]
  S2 --> S3["lvextend -l +100%FREE vg/lv<br/>hoặc -L +Nm"]
  S3 --> S4["resize2fs / xfs_growfs / btrfs filesystem resize max"]
  S4 --> D["Đọc lại: Xong: thiết bị giờ X, filesystem Y"]
  S1 & S2 & S3 & S4 -.->|"lệnh lỗi"| STOP["Dừng ở đó, các lệnh trước đã chạy xong"]
```

**Đọc** (`DiskScript`, chỉ đọc, `timeout 30` cho từng lệnh nếu có):

| Mục | Nguồn |
|---|---|
| Thiết bị khối | Từng mục trong `/sys/class/block/*` (không dùng `lsblk`, vì BusyBox và bản cài tối thiểu không có): cỡ, phân vùng, vị trí bắt đầu, thiết bị cha, tên/uuid device-mapper, mức và trạng thái RAID md, chỉ đọc, tháo rời, HDD/SSD, model, thiết bị con. Bỏ `ram*`, `zram*`, `fd*`, thiết bị cỡ 0 |
| Kiểu bảng phân vùng | Đọc 8 byte ở sector 1 và ở byte 4096 bằng `dd`: `EFI PART` là GPT, không thì MBR |
| Filesystem | `blkid -c /dev/null`, `/proc/self/mountinfo`, `df -P -k`; cỡ thật của filesystem: `dumpe2fs -h` (ext), `xfs_info` (xfs) |
| Swap | `/proc/swaps` |
| LVM (nếu có `pvs`) | `pvs`, `vgs`, `lvs` với `--units b` (cỡ chính xác tới byte), kèm `lv_attr` và `segtype` |
| Khác | `/proc/mdstat`, `/etc/fstab`, có những công cụ nào: growpart, resize2fs, xfs_growfs, btrfs, pvresize, lvextend, losetup |

Chỗ trống chỉ tính khi ≥ 2 MiB; với GPT chừa 33 sector cuối (bảng GPT dự phòng). Phiên bản (để phát hiện thay đổi) là SHA-256 của phần thiết bị khối, LVM và swap.

**Quét lại dung lượng** (không có hộp xác nhận, vì chỉ bảo kernel đọc lại):

| Loại đĩa | Lệnh |
|---|---|
| SCSI, virtio-scsi | `echo 1 > /sys/class/block/<đĩa>/device/rescan` |
| NVMe | `echo 1 > /sys/class/block/<đĩa>/device/rescan_controller` |
| loop | `losetup -c /dev/loopN` |
| "Tìm disk mới" | `for h in /sys/class/scsi_host/host*/scan; do [ -w "$h" ] && echo '- - -' > "$h"; done` |
| Khác (virtio-blk...) | Báo: thường tự cập nhật, nếu không thì cần khởi động lại server |

**Lập kế hoạch nới rộng**

| Chọn | Các bước | Bị từ chối khi |
|---|---|---|
| LV | Với mỗi PV của VG: `growpart <đĩa> <số>` nếu phân vùng chứa PV có chỗ trống phía sau; `pvresize <PV>`; rồi `lvextend -l +100%FREE <vg>/<lv>` hoặc `lvextend -L +<N>m <vg>/<lv>` (làm tròn lên theo extent); rồi nới filesystem | LV thin, snapshot, RAID, cache (chỉ nhận linear/striped); xin nhiều hơn chỗ có ("chỉ thêm được tối đa ...") |
| PV | `growpart` + `pvresize`; chỗ mới nằm trong VG, chưa thuộc LV nào | |
| Phân vùng | `growpart` rồi nới filesystem | Phân vùng đang thuộc LVM/md/dm (chọn thiết bị đó), MBR logical/extended |
| Cả đĩa không phân vùng | Chỉ nới filesystem | Đĩa có phân vùng (chọn phân vùng), không có filesystem |
| LUKS, multipath, RAID md | | Luôn từ chối: làm tay (ví dụ `mdadm --grow`) |

Bước nới filesystem: ext2/3/4 đang mount → `resize2fs <thiết bị>` (nới khi đang chạy); chưa mount → chỉ ghi chú chạy `e2fsck -f` rồi `resize2fs` bằng tay. xfs → `xfs_growfs <điểm mount>`. btrfs một thiết bị → `btrfs filesystem resize max <điểm mount>` (nhiều thiết bị thì làm tay). Swap → chỉ ghi chú `swapoff`, `mkswap`, `swapon`. `lvextend` không dùng `-r`; filesystem được nới ở bước riêng để thấy rõ từng bước.

Thiếu công cụ thì báo đúng tên gói theo distro:

| Công cụ | Debian/Ubuntu | RHEL/Rocky/Fedora | SUSE | Alpine |
|---|---|---|---|---|
| growpart | cloud-guest-utils | cloud-utils-growpart | growpart | cloud-utils-growpart |
| resize2fs | e2fsprogs | e2fsprogs | e2fsprogs | e2fsprogs-extra |
| xfs_growfs | xfsprogs | xfsprogs | xfsprogs | xfsprogs-extra |
| btrfs | btrfs-progs | btrfs-progs | btrfsprogs | btrfs-progs |
| pvresize, lvextend | lvm2 | lvm2 | lvm2 | lvm2 |

kèm lệnh `apt install` / `dnf install` / `zypper install` / `apk add` và gợi ý bật Internet cho server trước.

**Chạy**

- Kế hoạch có ID ngẫu nhiên, giữ trong app. Các bước phải chạy **đúng thứ tự**, mỗi bước một lần gọi; kế hoạch đã xong, đã lỗi hoặc cũ thì bị từ chối.
- Bước đầu tiên đọc lại ổ đĩa; nếu phiên bản khác lúc lập kế hoạch: "ổ đĩa trên server vừa thay đổi so với lúc lập kế hoạch: chưa chạy gì".
- Mỗi lệnh gửi lên root shell dạng `<lệnh>` + `echo; echo @@rc $?`, giới hạn 5 phút (30 phút cho bước nới filesystem). Ý định: mã 0 là OK (`growpart` trả 1 kèm `NOCHANGE` cũng tính là OK), lỗi thì dừng kế hoạch. **Lưu ý lỗi đã biết (mục 14.1)**: hiện mã đọc về luôn là 0, nên một bước lỗi vẫn hiện ✓ và bước sau vẫn chạy. Các bước sau thường cũng không làm được gì (ví dụ không có chỗ để `lvextend`), và dòng "Xong" cuối cùng lấy từ lần đọc lại nên vẫn cho thấy cỡ thật.
- Trong lúc chạy, nút Huỷ bị khoá và Esc bị chặn.
- Ổ đĩa không có giai đoạn tự hoàn tác: nới rộng là thao tác một chiều nhưng không mất dữ liệu. Hộp xác nhận khuyên có bản sao lưu hoặc snapshot máy ảo trước.

### 6.7. Tên máy & giờ

Đổi tên máy (kèm `/etc/hosts`), múi giờ, bật/tắt đồng bộ giờ NTP, đặt server NTP riêng, đồng bộ ngay, chỉnh giờ server theo máy bạn. Chạy bằng root shell chung. Code: [internal/sysinfo/timehost.go](../internal/sysinfo/timehost.go), [internal/desktop/timehost.go](../internal/desktop/timehost.go), `time-dialog`.

```mermaid
flowchart TD
  O["Mở Tên máy & giờ"] --> R["TimeHostScript (root, chỉ đọc)"]
  R --> V["3 thẻ: Tên máy / Giờ / Đồng bộ giờ (NTP)<br/>đồng hồ server chạy từng giây trên giao diện"]
  V --> A{"Thao tác"}
  A -->|"Đổi tên (có xác nhận)"| H["SetHostnameScript"]
  A -->|"Đặt múi giờ"| Z["SetTimezoneScript"]
  A -->|"Bật / tắt NTP"| N["SetNTPScript"]
  A -->|"Server NTP / Về mặc định"| NS["SetNTPServersScript"]
  A -->|"Đồng bộ ngay"| SN["SyncNowScript"]
  A -->|"Chỉnh giờ theo máy này (có xác nhận)"| CK["SetClockScript"]
  H & Z & N & NS & SN & CK --> RR["TimeAction: đọc lại trạng thái mới nhất → sinh script từ đó<br/>→ chạy (2 phút) → đọc lại → hiện Kết quả lần làm gần nhất"]
```

**Đọc** (`TimeHostScript`):

| Mục | Nguồn |
|---|---|
| Init | systemd nếu có `/run/systemd/system`; openrc nếu có `rc-service`; còn lại sysv |
| Tên máy | `hostname`; tên tĩnh trong `/etc/hostname` hoặc `/etc/HOSTNAME`; `hostnamectl --pretty` (systemd); `hostname -f` |
| `/etc/hosts` | Các dòng không phải chú thích; giao diện chỉ hiện dòng chứa tên máy (không có thì cảnh báo) |
| Múi giờ | `timedatectl show -p Timezone --value` → `timedatectl status` → `readlink /etc/localtime` → `/etc/timezone` |
| Giờ | `date +%s`, `date '+%Y-%m-%d %H:%M:%S %Z (%z)'`; độ lệch = giờ server − giờ máy bạn (sai số 1-2 giây do thời gian truyền) |
| Đồng bộ, RTC theo giờ địa phương | `timedatectl status`; với chrony không có timedatectl thì "Leap status Normal" trong `chronyc tracking` |
| Chương trình NTP | Tìm lần lượt chrony (chronyd/chrony), systemd-timesyncd, ntpd (ntp/ntpsec), openntpd; ưu tiên cái đang chạy, rồi cái đã cài. ntpd là BusyBox thì ghi nhận là busybox |
| Server NTP đang cấu hình | chrony: dòng `server/pool/peer` trong `/etc/chrony.conf`, `/etc/chrony/chrony.conf`, `conf.d`, `sources.d`, `chrony.d`; timesyncd: `NTP=`/`FallbackNTP=` trong `timesyncd.conf` và `.d/*.conf`; ntpd: `/etc/ntp.conf`, `/etc/ntpsec/ntp.conf`, `/etc/ntpd.conf`; BusyBox: `NTPD_OPTS` trong `/etc/conf.d/ntpd` |
| Chi tiết đồng bộ thô | `chronyc -n tracking; chronyc -n sources` / `timedatectl timesync-status` / `ntpq -pn` |
| Proxmox VE | Có `/etc/pve` (chỉ kiểm tra có hay không, không đọc gì trong đó) |
| cloud-init | Có `/etc/cloud/cloud.cfg`; có `preserve_hostname: true` không |
| Danh sách múi giờ | `timedatectl list-timezones`, không có thì liệt kê `/usr/share/zoneinfo` |

**Các thao tác và lệnh thật**

1. **Đổi tên máy** (có hộp xác nhận). Từ chối: tên sai chuẩn RFC 1123, dài hơn 253 ký tự, `localhost`, hoặc **server là node Proxmox VE** (đổi tên node phá cluster; giao diện ẩn luôn ô nhập).
   ```sh
   cp -p /etc/hosts /etc/hosts.bak || exit 1
   undo() { cat /etc/hosts.bak > /etc/hosts; echo "...đã trả lại như cũ."; exit 1; }
   # trên các dòng 127.x / ::1: đổi tên cũ thành tên mới (dòng IP khác không đụng)
   sed -E '/^[[:space:]]*(127\.|::1)/ s/([[:space:]])<cũ>([[:space:].]|$)/\1'"$ns"'\2/g' /etc/hosts.bak > /etc/hosts || undo
   # chưa có dòng nào chứa tên mới thì thêm
   printf '127.0.1.1\t%s\n' "$ns" >> /etc/hosts || undo
   # systemd: hostnamectl set-hostname; không thì ghi /etc/hostname (+ /etc/HOSTNAME) và hostname <mới>
   ```
   `/etc/hosts` được sửa **trước** để sudo vẫn phân giải được tên máy. Bản cũ để ở `/etc/hosts.bak`. Với cloud-init chỉ cảnh báo (tên có thể bị đặt lại khi khởi động), không sửa `cloud.cfg`.
2. **Múi giờ** (không hộp xác nhận; chỉ nhận múi có trong danh sách của server). Phải có `/usr/share/zoneinfo/<múi>` (không thì gợi ý cài tzdata). systemd: `timedatectl set-timezone <múi>`; không thì `ln -sf /usr/share/zoneinfo/<múi> /etc/localtime`, ghi `/etc/timezone` (nếu có file đó, hoặc là Alpine), sửa `ZONE=` trong `/etc/sysconfig/clock` nếu có.
3. **Bật / tắt NTP**: điều khiển thẳng chương trình NTP tìm được (không dùng `timedatectl set-ntp`). Không có chương trình NTP nào thì từ chối và gợi ý cài chrony (bật Internet trước).

   | Init | Bật | Tắt |
   |---|---|---|
   | systemd | `systemctl enable --now <unit>`; 1 giây sau chưa chạy thì in 8 dòng `systemctl status` và báo lỗi | `systemctl disable --now <unit>` |
   | OpenRC | `rc-update add <s> default; rc-service <s> start` | `rc-service <s> stop; rc-update del <s> default` |
   | SysV | `service <s> start` + `update-rc.d <s> enable` hoặc `chkconfig <s> on` | `service <s> stop` + `disable` / `off` |
4. **Server NTP riêng / Về mặc định** (tối đa 8 server, mỗi cái là IP hoặc tên hợp lệ):
   - chrony, ntpd: sao lưu `<file>.bak`; xoá khối cũ `# BEGIN ntp-servers ... # END ntp-servers`, bỏ dấu `#ntp-servers# ` ở các dòng đã đánh dấu lần trước; nếu có server mới thì thêm dấu `#ntp-servers# ` vào đầu các dòng `server/servers/pool/peer` đang dùng, rồi thêm khối mới với `server <h> iburst`. Các file include của chrony chỉ bị đánh dấu dòng.
   - systemd-timesyncd: ghi `/etc/systemd/timesyncd.conf.d/ntp-servers.conf` (`[Time]` / `NTP=...`); "Về mặc định" xoá file đó.
   - BusyBox ntpd: sửa `NTPD_OPTS="-N -p h1 -p h2..."` trong `/etc/conf.d/ntpd` (có `.bak`); mặc định `-N -p pool.ntp.org`.
   - openntpd: từ chối, sửa tay.
   - Restart chương trình NTP nếu nó đang chạy. "Về mặc định" trả lại đúng các dòng gốc của distro.
5. **Đồng bộ ngay** (chỉ khi NTP đang chạy): chrony `chronyc -a 'burst 4/4'; sleep 6; chronyc -a makestep; chronyc -n tracking`; timesyncd `systemctl restart systemd-timesyncd; sleep 5; timedatectl timesync-status`; ntpd/BusyBox/openntpd: restart, `sleep 5`, `ntpq -pn`.
6. **Chỉnh giờ server theo máy này** (có hộp xác nhận; năm phải trong 2020-2100): `date -u -s 'YYYY-MM-DD HH:MM:SS'` theo giờ UTC của máy bạn, rồi `hwclock --systohc` (hoặc `hwclock -w`) nếu có. Có `grep` kiểm tra chữ "can't / cannot / not permitted" vì `date -s` của BusyBox trả 0 cả khi lỗi. Nếu NTP đang chạy thì cảnh báo NTP sẽ chỉnh lại.

Không làm: đổi đồng hồ phần cứng giữa giờ địa phương và UTC (chỉ cảnh báo), sửa `cloud.cfg`, cài gói, đặt "pretty hostname".

File có thể bị thay đổi: `/etc/hosts` (+ `.bak`), `/etc/hostname`, `/etc/HOSTNAME`, `/etc/localtime`, `/etc/timezone`, `/etc/sysconfig/clock`, file cấu hình chrony/ntp (+ `.bak`), `/etc/systemd/timesyncd.conf.d/ntp-servers.conf`, `/etc/conf.d/ntpd` (+ `.bak`), trạng thái bật/tắt của service NTP, đồng hồ hệ thống và đồng hồ phần cứng.

### 6.8. SSH tunnel

Mở một cổng trên máy Windows dẫn tới một địa chỉ mà **server nhìn thấy** (kiểu `ssh -L`), hoặc một proxy SOCKS ra mạng của server (kiểu `ssh -D`). **Không có forward ngược (`-R`).** Không chạy lệnh nào, không cần sudo, không cài gì trên server. Code: [internal/desktop/tunnel.go](../internal/desktop/tunnel.go), [internal/store/tunnels.go](../internal/store/tunnels.go), `tun-dialog`.

```mermaid
sequenceDiagram
  autonumber
  participant P as Chương trình trên Windows<br/>(trình duyệt, DBeaver...)
  participant L as LawOps: cổng nghe 127.0.0.1:cổng
  participant S as sshd trên server
  participant T as Đích (ví dụ 127.0.0.1:5432 của server)
  P->>L: Nối TCP tới 127.0.0.1:cổng
  alt Tunnel kiểu SOCKS
    P->>L: Bắt tay SOCKS5 (không mật khẩu) hoặc SOCKS4/4a, CONNECT host:cổng (15 giây)
  end
  L->>S: Mở kênh direct-tcpip trên kết nối SSH của tab
  S->>T: sshd tự nối TCP tới đích (tên miền do server phân giải)
  T-->>S: OK
  S-->>L: Kênh mở
  loop Tới khi một bên đóng
    P->>L: Dữ liệu
    L->>S: Qua kênh SSH (mã hoá)
    S->>T: Dữ liệu
    T-->>P: Chiều ngược lại
  end
```

- **Kiểu `local`**: cổng trên Windows → `host:cổng` nhìn từ server. Ví dụ `127.0.0.1:5432` là PostgreSQL chạy ngay trên server, `10.0.0.5:80` là máy trong mạng nội bộ của server.
- **Kiểu `socks`**: SOCKS5 không xác thực (client đòi mật khẩu bị từ chối), chỉ lệnh CONNECT, nhận IPv4, IPv6, tên miền; cũng nhận SOCKS4/4a. Tên miền được chuyển nguyên cho server phân giải. Nối lỗi thì trả mã SOCKS5 5 (hoặc SOCKS4 0x5b).
- **Chỉ nghe ở `127.0.0.1`** (cố định trong code, không có tuỳ chọn đổi), nên máy khác trong LAN không dùng nhờ được. Cổng để trống thì chọn cổng trống tự động; tunnel đã lưu phải có cổng cố định. Cổng đang bị chương trình khác dùng thì báo "không mở được cổng N trên máy này".
- **Trên server**: chỉ là kênh `direct-tcpip` mà sshd tự mở. Cần sshd cho phép (`AllowTcpForwarding`); bị cấm thì app thêm gợi ý "(server tắt AllowTcpForwarding trong sshd_config)". Nhật ký sshd có thể ghi các kết nối forward này tuỳ mức log.
- **Dữ liệu**: chép hai chiều, đếm byte vào/ra. Một bên đóng chiều gửi thì đóng chiều tương ứng bên kia; lỗi thì đóng cả hai.
- **Vòng đời**:
  - Tunnel thuộc về tab, sống trong bộ nhớ. "Dừng" đóng cổng nghe và mọi kết nối đang mở (có nhắc nếu đang có kết nối).
  - Đóng tab hoặc đổi tab sang server khác thì mọi tunnel của tab dừng.
  - Mất kết nối SSH: cổng nghe vẫn mở nhưng kết nối mới báo "tab đang mất kết nối tới server". App **không tự kết nối lại**; khi bạn bấm "Kết nối lại", tunnel tự dùng kết nối mới.
- **Tunnel đã lưu**: `%AppData%\lawops\tunnels.json`, gắn với một server đã lưu, hai tunnel của một server không trùng cổng; tuỳ chọn "Tự bật mỗi khi kết nối" (bật một lần khi tab của server đó kết nối xong; lỗi thì báo bằng thông báo nhỏ). Xoá server thì xoá luôn tunnel của nó. Xoá tunnel đã lưu không dừng tunnel đang chạy.
- **Giao diện**: danh sách đang chạy (địa chỉ, đích, số kết nối đang mở, tổng từ lúc bật, byte vào/ra, lỗi gần nhất; làm mới 1,5 giây một lần; nút Chép cho ra `socks5://127.0.0.1:cổng`), danh sách đã lưu, form tạo mới. Thanh trạng thái hiện "Tunnel: N".

### 6.9. Tường lửa

Xem và sửa tường lửa của server với ufw, firewalld, nftables hoặc iptables, tuỳ server đang dùng cái nào. Mọi thay đổi chạy dưới chế độ **tự hoàn tác**: server chụp lại tường lửa trước, và nếu trong 60 giây bạn không bấm "Giữ thay đổi" (ví dụ vì chính thay đổi đó làm mất kết nối) thì **server tự trả về như cũ**, không cần app. Chạy bằng root shell chung. Code: [internal/firewall/](../internal/firewall/) (đọc, lập kế hoạch, lệnh từng backend, hoàn tác, lưu khi khởi động), [internal/desktop/firewall.go](../internal/desktop/firewall.go), `fw-dialog` và `fw-review`.

#### 6.9.1. Đọc và nhận ra backend

`GatherScript` (2 phút; mỗi lệnh nặng có `timeout 20`; `LC_ALL=C`; thêm `/sbin:/usr/sbin` vào PATH):

| Mục | Lệnh |
|---|---|
| Distro, init, công cụ | `/etc/os-release`; `command -v` cho ufw, firewall-cmd, firewall-offline-cmd, nft, iptables(-save/-restore), ip6tables(-save/-restore), systemctl, rc-service, rc-update, setsid, systemd-run |
| ufw | `ufw version`, `ufw status verbose`, `ufw show added`, `DEFAULT_INPUT_POLICY` trong `/etc/default/ufw` |
| firewalld | `firewall-cmd --state`, có tự bật không; đang chạy: `--get-default-zone`, `--get-active-zones`, `--list-all-zones` (runtime và `--permanent`); đã dừng: `firewall-offline-cmd`; cổng của từng service trong các file XML |
| nftables | `nft -a list ruleset` (kèm handle) |
| iptables | `iptables -V`, `iptables-save`, `ip6tables-save` |
| Lưu khi khởi động | Có những file nào: `/etc/nftables.conf`, `/etc/sysconfig/nftables.conf`, `/etc/nftables.nft`, `/etc/iptables/rules.v4/v6`, `/etc/sysconfig/iptables`, `/etc/iptables/rules-save`...; service nftables / netfilter-persistent / iptables có bật không |
| Hoàn tác đang chờ | Có thư mục `/run/fw-rollback.*` không; nội dung `/run/fw-rollback.last` (lần tự hoàn tác gần nhất) |

- **Phiên bản** = 16 ký tự đầu SHA-256 của các phần trên (bỏ bộ đếm gói tin). Dùng để phát hiện tường lửa bị sửa ở chỗ khác.
- **Kết nối SSH của bạn**: lấy từ `$SSH_CONNECTION` (IP máy bạn như server thấy, cổng SSH của server).
- **Chọn backend**, theo thứ tự: ufw đang bật → firewalld đang chạy → nftables đang lọc → iptables đang lọc → ufw đã cài nhưng tắt → firewalld đã cài nhưng dừng → không có. "Đang lọc" nghĩa là chain input có chính sách drop hoặc có quy tắc drop/reject.
- **Chain của chương trình khác chỉ xem, không sửa**: docker, libvirt, kubernetes (kube-, cni-, cali-, flannel, weave, cilium), fail2ban, tailscale, crowdsec, và chain nội bộ của ufw/firewalld. iptables-nft: các bảng tương thích của iptables không bị đọc trùng thành nftables.

#### 6.9.2. Thao tác và kiểm tra đầu vào

Thao tác: mở cổng, chặn cổng, cho phép IP, chặn IP, xoá quy tắc, bật, tắt, đổi chính sách mặc định (cho phép / chặn drop / từ chối reject). Cổng `1-65535` hoặc khoảng `a-b`/`a:b`, tcp hoặc udp; nguồn là IP hoặc CIDR (chuẩn hoá về địa chỉ mạng); ghi chú ≤ 64 ký tự không dấu; zone firewalld phải là zone đang dùng.

**Không cắt chính kết nối SSH đang dùng** (`sshSafe`): app mô phỏng thứ tự quy tắc **trước và sau** thay đổi cho một kết nối SSH mới từ IP của bạn tới cổng SSH. Nếu trước thì qua mà sau thì bị chặn: từ chối, "thay đổi này sẽ chặn chính kết nối SSH đang dùng (IP → cổng), nên không làm". Bật tường lửa hay đổi chính sách sang chặn thì không từ chối mà **tự chèn quy tắc cho phép SSH trước**.

#### 6.9.3. Lệnh thật theo từng backend

| Thao tác | ufw | firewalld (đang chạy: cả runtime lẫn `--permanent`; đã dừng: `firewall-offline-cmd`) | nftables (`nft '...'`) | iptables (cả ip6tables khi không có nguồn) |
|---|---|---|---|---|
| Mở cổng | `ufw allow 8443/tcp comment '...'` | `--zone=Z --add-port=8443/tcp` | `insert rule ... tcp dport 8443 accept` trước drop cuối, hoặc `add rule` | `-I INPUT <vị trí> -p tcp -m tcp --dport 8443 -j ACCEPT` trước DROP/REJECT cuối |
| Cho phép IP (+cổng) | `ufw allow from <ip> [to any port p proto t]` | `--add-rich-rule='rule family=... source address=... [port ...] accept'` | `... ip saddr <ip> ... accept` | `-s <ip> ... -j ACCEPT` |
| Chặn cổng / IP | `ufw deny ...`; chặn IP: `ufw prepend deny from <ip>` (ufw ≥ 0.36) | rich rule `... drop` | `insert rule ...` ở đầu chain, `drop` | `-I INPUT 1 ... -j DROP` |
| Xoá | `ufw delete <đúng quy tắc trong ufw show added>` | `--remove-port/service/rich-rule/source`, ở runtime và/hoặc permanent tuỳ nơi có | `delete rule <bảng> <chain> handle N` | `-D INPUT/OUTPUT/FORWARD <đúng quy tắc>` |
| Bật | (thêm SSH nếu cần) `ufw --force enable` | (mở cổng SSH nếu cần) `systemctl enable --now firewalld` / OpenRC `rc-update add` + `rc-service start` | Quy tắc nền: `ct state established,related accept`, `iif "lo" accept`, ICMP, `tcp dport <ssh> accept`; rồi `chain ... { policy drop; }`. Không có chain nào thì tạo bảng riêng `inet host_filter` | Quy tắc nền tương tự bằng `-I INPUT 1`, rồi `-P INPUT DROP` |
| Tắt | `ufw disable` | `systemctl disable --now firewalld` | `policy accept` (quy tắc chặn vẫn còn) | `-P INPUT ACCEPT` (quy tắc chặn vẫn còn) |
| Chính sách | `ufw default allow/deny/reject incoming` | `--permanent --set-target=ACCEPT/DROP/%%REJECT%%` + `--reload` (mất quy tắc chỉ có ở runtime, có cảnh báo) | accept hoặc drop (reject bị từ chối) | DROP: `-P INPUT DROP`; reject: thêm `-A INPUT -j REJECT`; allow: `-P INPUT ACCEPT` + xoá REJECT cuối |

Mọi giá trị đi qua hàm đặt nháy shell. Các lệnh được ghép thành script:

```sh
export LC_ALL=C
PATH=$PATH:/sbin:/usr/sbin:/usr/local/sbin
printf '%s\n' '$ <lệnh 1>'
<lệnh 1> || { rc=$?; echo "@@failed $rc"; exit $rc; }
...
echo @@done
```

(Tường lửa dựa vào dấu `@@done` / `@@failed` do chính script in ra, nên **không** bị lỗi mã thoát ở mục 14.1.)

#### 6.9.4. Áp dụng với tự hoàn tác

```mermaid
sequenceDiagram
  autonumber
  participant U as Bạn
  participant G as LawOps (Go)
  participant R as Root shell
  participant W as watch.sh trên server<br/>(tách khỏi phiên SSH)
  U->>G: Xem trước (FwPlan): kế hoạch có ID dùng một lần
  G-->>U: Hộp xem trước: tóm tắt, ghi chú, từng lệnh, việc lưu khi khởi động
  U->>G: Áp dụng (FwApply)
  G->>R: Đọc lại tường lửa
  alt Phiên bản khác lúc xem trước, hoặc đang có thay đổi chờ
    G-->>U: Từ chối, chưa làm gì, tải lại
  end
  G->>G: Lập lại kế hoạch, lệnh phải y hệt lúc xem trước
  G->>R: ArmScript: mktemp -d /run/fw-rollback.XXXXXX (0700),<br/>chụp tường lửa hiện tại, viết restore.sh và watch.sh
  R->>W: systemd-run --unit=fw-rollback-XXXXXX (không có thì setsid, rồi nohup)
  R-->>G: @@armed /run/fw-rollback.XXXXXX
  G->>R: Chạy các lệnh thay đổi
  alt Có lệnh lỗi (@@failed)
    G->>R: RevertScript ngay
    G-->>U: Lỗi ... đã hoàn tác những gì đã chạy
  end
  G->>G: Kiểm tra còn liên lạc: phiên SSH mới chạy true (15 giây)
  G-->>U: Đếm ngược 60 giây: Giữ thay đổi / Hoàn tác ngay
  alt Bấm Giữ thay đổi
    G->>R: KeepScript: touch keep
    W->>W: Thấy keep: xoá thư mục, thoát
    G->>R: Lưu để còn sau khi khởi động lại (nft/iptables)
  else Bấm Hoàn tác ngay
    G->>R: touch now
    W->>W: Chạy restore.sh ngay
  else Không bấm gì, hoặc mất kết nối
    W->>W: Hết 60 lần sleep 1: chạy restore.sh,<br/>ghi giờ vào /run/fw-rollback.last
    Note over U,W: Lần mở sau: Server đã tự hoàn tác một thay đổi tường lửa lúc ...
  end
```

**Chụp và trả lại** theo backend:

| Backend | Chụp | Trả lại |
|---|---|---|
| ufw | `tar` thư mục `etc/ufw` và `etc/default/ufw`; ghi nhớ đang bật hay không | Giải nén thay thư mục cũ; đang bật thì `ufw reload` (hoặc `--force enable`), trước tắt thì `ufw disable` |
| firewalld | `tar etc/firewalld`; ghi nhớ đang chạy, có tự bật | Trả thư mục; `systemctl enable/disable`; `firewall-cmd --reload` (hoặc start/stop); thêm lại quy tắc chỉ có ở runtime |
| nftables | `nft list table <họ> <bảng>` cho mọi bảng có thể bị đụng, cả `inet host_filter` | `nft -f` một file gồm `add table`, `delete table`, nội dung cũ: thay cả bảng một lần; bảng trước chưa có thì xoá |
| iptables | `iptables-save` (và `ip6tables-save`) | `iptables-restore` toàn bộ bản chụp |

`watch.sh` đếm 60 lần `sleep 1`, dừng sớm khi có file `keep` hoặc `now`; có `keep` thì xoá thư mục và thoát; không thì đánh dấu `restoring`, chạy `restore.sh` ghi log vào `/run/fw-rollback.log`, và (nếu không phải do bạn bấm Hoàn tác) ghi giờ vào `/run/fw-rollback.last`. `/run` là tmpfs nên khởi động lại thì mọi thứ này biến mất.

#### 6.9.5. Lưu để còn sau khi khởi động lại (chỉ khi bấm "Giữ thay đổi")

| Backend | Việc làm |
|---|---|
| ufw | Không cần: ufw tự lưu |
| firewalld | Không cần: mọi thay đổi đã làm cả `--permanent` (hoặc offline) |
| nftables | `nft list table` vào `/etc/nftables.d/zz-<họ>-<bảng>.nft` (qua file `.tmp` rồi đổi tên), thêm `include "/etc/nftables.d/*.nft"` vào file chính (`/etc/nftables.nft`, `/etc/sysconfig/nftables.conf` hoặc `/etc/nftables.conf`) nếu chưa có. Service nftables chưa bật thì chỉ nhắc, không bật hộ |
| iptables | `iptables-save` bỏ các dòng của docker, kube, fail2ban, libvirt, tailscale, crowdsec... (chúng tự tạo lại) vào `/etc/iptables/rules.v4` (Debian, iptables-persistent), `/etc/sysconfig/iptables` (RHEL, iptables-services) hoặc `/etc/iptables/rules-save` (Alpine/OpenRC); tương tự cho IPv6. Không biết lưu ở đâu thì báo thay đổi sẽ mất khi khởi động lại |

Giao diện: nhãn backend và trạng thái, dòng "SSH: IP → cổng (luôn được giữ)", chọn chính sách, nút bật/tắt, form thêm quy tắc, bảng quy tắc (hướng, hành động, cổng, nguồn, card, zone/loại, ghi chú, nút Xoá), chain của chương trình khác (chỉ xem), output thô của ufw/firewall-cmd/nft/iptables-save. Trong lúc có thay đổi chờ xác nhận, mọi nút khác bị khoá.

### 6.10. User & SSH key

Xem tài khoản, nhóm, sudo, key SSH, cấu hình sshd liên quan; thêm/xoá key, tạo/xoá user, đặt mật khẩu, khoá/mở khoá, cấp/bỏ sudo. Chạy bằng root shell chung. **Hash mật khẩu không bao giờ rời server**: script chỉ gửi về *loại* mật khẩu (có, không có, bị khoá, rỗng) và ngày hết hạn. Code: [internal/sysinfo/users.go](../internal/sysinfo/users.go), [internal/desktop/users.go](../internal/desktop/users.go), `users-dialog` và các hộp `users-create`, `users-pw`, `users-del`.

**Đọc** (`UsersScript`):

| Mục | Nguồn |
|---|---|
| Bạn là ai | `${SUDO_USER:-$(id -un)}` |
| Tài khoản, nhóm | `getent passwd` / `getent group` (không có thì `/etc/passwd`, `/etc/group`), tối đa 5000 dòng |
| Mật khẩu | `awk` trên `/etc/shadow` chỉ in `tên:loại:ngày-hết-hạn`. Loại: rỗng / `!` hoặc `*` (không mật khẩu, chỉ key) / `!`+hash (bị khoá) / hash (có mật khẩu) |
| sudo | Có lệnh sudo không; các dòng quy tắc (không phải chú thích, không phải `Defaults`) trong `/etc/sudoers` và `/etc/sudoers.d/*`, kèm tên file |
| Đăng nhập lần cuối | `lastlog` hoặc `lastlog2` |
| sshd | `sshd -T` lọc: permitrootlogin, passwordauthentication, pubkeyauthentication, authorizedkeysfile, allowusers, allowgroups, denyusers, denygroups... |
| Key | `<home>/.ssh/authorized_keys` của từng user có home thật (tối đa 500 dòng) |
| Quyền thư mục | `stat -c '%a:%U'` của home, `~/.ssh`, `authorized_keys` |
| Công cụ có sẵn | useradd/usermod/userdel/chage/gpasswd/chpasswd hoặc bản BusyBox (adduser/deluser/addgroup/delgroup), visudo, restorecon |

Go tự suy ra: ai có sudo (uid 0; có tên trong quy tắc sudoers; hoặc thuộc nhóm `%sudo`/`%wheel`/`%admin` có quy tắc), key nào hỏng, quyền `~/.ssh` sai (có quyền ghi cho nhóm/người khác, hoặc chủ sở hữu lạ: sshd StrictModes sẽ bỏ qua key), tài khoản hệ thống (uid < 1000 hoặc 65534), đăng nhập được không (shell không phải nologin/false). Cảnh báo: mật khẩu rỗng, hết hạn, quyền sai, không có key mà sshd tắt đăng nhập bằng mật khẩu, root mà PermitRootLogin no, không có trong AllowUsers, AuthorizedKeysFile không mặc định, dòng hỏng trong `authorized_keys`.

```mermaid
flowchart TD
  A["Bấm thao tác"] --> GUI{"Giao diện kiểm tra<br/>+ hộp xác nhận (trừ Thêm key, Mở khoá)"}
  GUI --> R1["UsersAction: đọc lại tài khoản mới nhất"]
  R1 --> CHK{"Kiểm tra trong Go"}
  CHK -->|"khoá / xoá / bỏ sudo của root<br/>hoặc chính bạn"| NO1["Từ chối: công cụ sẽ tự khoá mình ra ngoài"]
  CHK -->|"xoá key hợp lệ cuối cùng của chính bạn"| NO2["Từ chối"]
  CHK -->|"xoá tài khoản hệ thống, gõ sai tên xác nhận"| NO3["Từ chối"]
  CHK -->|"hợp lệ"| RUN["Chạy script (2 phút)"]
  RUN --> R2["Đọc lại, hiện danh sách mới + output thô"]
```

**Các thao tác và lệnh thật** (đầu mỗi script: `LC_ALL=C`, thêm sbin vào PATH):

| Thao tác | Lệnh trên server | Ghi chú |
|---|---|---|
| Thêm key | `mkdir -p ~/.ssh && chmod 700 && chown user:group`; thêm dòng xuống cuối `authorized_keys` (thêm xuống dòng trước nếu file thiếu); `chmod 600`, `chown`; `restorecon -R ~/.ssh` nếu có SELinux | Key phải là public key một dòng hợp lệ, RSA ≥ 2048 bit, không trùng key đã có. Từ chối nếu `~/.ssh` hoặc `authorized_keys` là symlink. Dán private key bị chặn ngay ở giao diện. Đây cũng là cách duy nhất công cụ sửa quyền `~/.ssh` |
| Xoá key | `cp -p authorized_keys authorized_keys.bak`; `awk` bỏ mọi dòng chứa đúng phần base64 của key đó; lỗi thì chép bản cũ lại | Có xác nhận (loại, vân tay, ghi chú) |
| Tạo user | `useradd -m -s <shell> -c <họ tên> <tên>` (BusyBox: `adduser -D -s ... -g ... <tên>`); đặt trường mật khẩu thành `*` (để đăng nhập bằng key vẫn được khi sshd không dùng PAM); cấp sudo nếu chọn; thêm key nếu có; đặt mật khẩu nếu có (script thứ hai) | Tên `^[a-z_][a-z0-9_-]{0,31}$`, chưa tồn tại; shell phải có trong `/etc/shells` |
| Đặt mật khẩu | `printf '%s\n' '<tên>:<mật khẩu>' \| chpasswd` (BusyBox: `chpasswd -c sha512`); "bắt đổi lần sau": `chage -d 0 <tên>` | Xem đường đi của mật khẩu ngay dưới |
| Khoá | `usermod -L <tên>; usermod -e 1 <tên>` (BusyBox: sửa `/etc/shadow` bằng awk, có bản `/etc/shadow-`) | Không đăng nhập được bằng mật khẩu lẫn key; phiên đang mở vẫn chạy |
| Mở khoá | `chage -E -1 <tên>; usermod -U <tên>`; mật khẩu chỉ còn `!` thì đặt `*` | Nút chỉ hiện với tài khoản đã hết hạn |
| Cấp sudo | Có nhóm `sudo`/`wheel`/`admin` được sudoers cho phép: `usermod -aG <nhóm> <tên>` (BusyBox: `addgroup <tên> <nhóm>`). Không thì ghi `/etc/sudoers.d/90-user-<tên>` = `<tên> ALL=(ALL:ALL) ALL` (umask 077, `chmod 440`, **kiểm tra bằng `visudo -cf` trước khi đổi tên vào chỗ**) | Vẫn phải nhập mật khẩu khi sudo (không NOPASSWD) |
| Bỏ sudo | `gpasswd -d <tên> sudo/wheel/admin` (BusyBox: `delgroup`); `rm -f /etc/sudoers.d/90-user-<tên>` | Không sửa các file sudoers khác: chỉ nhắc sửa bằng visudo |
| Xoá user | `userdel [-r] <tên>` (BusyBox: `deluser`, `delgroup`, xoá home chỉ khi nằm dưới `/home/`); `rm -f /etc/sudoers.d/90-user-<tên>` | Phải gõ đúng tên; tuỳ chọn xoá cả home |

**Đường đi của mật khẩu khi đặt mật khẩu**

```mermaid
flowchart LR
  F["Ô nhập (gõ 2 lần)<br/>xoá ngay khi gửi hoặc đóng hộp"] --> GO["Go: dùng một lần, không lưu,<br/>không ghi log"]
  GO --> CH["Kênh SSH mã hoá<br/>stdin của root shell"]
  CH --> PF["printf (lệnh có sẵn trong shell,<br/>không hiện trong ps)"]
  PF --> CP["chpasswd đọc từ stdin<br/>tự băm và ghi /etc/shadow"]
```

Mật khẩu không bao giờ nằm trong file tạm hay dòng lệnh của tiến trình. Một test kiểm tra mật khẩu không xuất hiện lại trong output trả về. Lưu ý: nếu server bật ghi I/O của sudo (`log_input`) thì nội dung đi vào root shell, kể cả dòng `chpasswd`, có thể bị ghi lại; đó là chính sách của server.

File có thể bị thay đổi: `/etc/passwd`, `/etc/shadow` (+ `/etc/shadow-` với BusyBox), `/etc/group`, `/etc/gshadow`, `~/.ssh/` và `authorized_keys` (+ `.bak`), `/etc/sudoers.d/90-user-<tên>`, thư mục home (tạo hoặc xoá).

## 7. Internet cho server (uplink + proxy-guard)

**Mục đích**: server không ra được Internet (mạng kín) nhưng cần cài gói (`apt`, `dnf`, `yum`, `zypper`, `apk`) hay kéo image (`podman`). Bật Internet cho một tab thì server **mượn Internet của laptop qua chính kết nối SSH của tab**, chỉ tới các domain được phép, có thời hạn, và tự hoàn tác mọi thay đổi khi tắt.

Code: [internal/uplink/](../internal/uplink/) (phiên, cài guard), [internal/proxy/](../internal/proxy/) (proxy và chính sách), [internal/config/config.go](../internal/config/config.go) (allowlist), [internal/desktop/internet.go](../internal/desktop/internet.go) (GUI), [guard/proxy-guard](../guard/proxy-guard) (script chạy trên server), [guard/install.sh](../guard/install.sh), [guard/uninstall.sh](../guard/uninstall.sh). Bản thiết kế gốc: [SPEC.md](SPEC.md) mục 4-11.

### 7.1. Đường đi của dữ liệu

```mermaid
flowchart LR
  subgraph SRV["Server"]
    P["apt / dnf / curl / podman ...<br/>chạy bằng root, _apt hoặc user của bạn"]
    FW{"Firewall trên lo:<br/>UID có được phép?"}
    L["127.0.0.1:cổng ngẫu nhiên 20000-60999<br/>sshd nghe hộ (reverse forward)"]
    P -->|"http://proxy:TOKEN@127.0.0.1:cổng"| FW
    FW -->|"UID khác"| X1["TCP reset"]
    FW -->|"root, _apt, user của bạn"| L
  end
  L ==>|"kênh SSH sẵn có của tab"| PX
  subgraph LAP["Laptop Windows, bên trong LawOps"]
    PX["Proxy HTTP trong LawOps<br/>không mở cổng nào trên laptop"]
    C1{"Token đúng?"}
    C2{"Domain và cổng<br/>có trong allowlist?"}
    C3{"Mọi IP phân giải ra<br/>đều là IP công khai?"}
    PX --> C1
    C1 -->|"sai: 407, sai 10 lần liền: dừng phiên"| X2["từ chối"]
    C1 -->|"đúng"| C2
    C2 -->|"không: 403"| X3["denied by proxy policy"]
    C2 -->|"có"| C3
    C3 -->|"không: 403 blocked_ip"| X4["từ chối"]
  end
  C3 -->|"nối đúng IP vừa kiểm tra"| NET(("Internet"))
```

Ba lớp bảo vệ chồng nhau:

1. **Cổng chỉ ở loopback của server**: reverse forward xin bind `127.0.0.1`. Guard đọc `/proc/net/tcp*` và **từ chối** nếu sshd nghe cổng đó ở địa chỉ khác (ví dụ server bật `GatewayPorts`): proxy không bao giờ lộ ra mạng. App không sửa cấu hình sshd.
2. **Firewall theo UID trên `lo`**: chỉ root, user `_apt` (apt tải gói bằng user này) và user bạn đăng nhập được kết nối tới cổng phiên. Danh sách UID do guard tự tính, không nhận từ app. Phần còn lại của firewall server không bị đụng tới.
3. **Token ngẫu nhiên mỗi phiên** (32 ký tự chữ-số, sinh bằng `crypto/rand`): proxy đòi `Proxy-Authorization: Basic proxy:<token>`, so sánh theo thời gian hằng; sai 10 lần liền thì dừng phiên. Token không bao giờ nằm trong dòng lệnh, log, file người khác đọc được, hay nhật ký.

Và trên laptop, **proxy chỉ cho**:

- Phương thức `CONNECT host:cổng` (đường hầm nguyên byte, **không giải mã TLS**) và `GET`/`HEAD` tới URL `http://` (cho kho gói không TLS nhưng có chữ ký GPG). Mỗi kết nối một yêu cầu; cái khác trả 405.
- Cổng 443; thêm 80 nếu bộ domain đó bật `http: true`.
- Tên miền khớp chính xác hoặc `*.đuôi` (`*.x.y` không khớp chính `x.y`). Địa chỉ IP gõ thẳng bị từ chối, trừ dải trong `allow_cidrs`.
- Phân giải DNS **trên laptop**; **mọi** IP trả về phải nằm ngoài các dải nội bộ/đặc biệt (`0.0.0.0/8, 10/8, 100.64/10, 127/8, 169.254/16, 172.16/12, 192.168/16, 224/4, 240/4, ::1, fc00::/7, fe80::/10, ff00::/8`, IPv4 trong IPv6). Rồi nối **đúng IP đã kiểm tra** (không phân giải lại, chống DNS rebinding).
- Tối đa 256 kết nối cùng lúc; giới hạn băng thông tuỳ chọn (`rate_limit_mbps`); mỗi kết nối rảnh 5 phút thì đóng.
- Mỗi yêu cầu, mỗi lần từ chối được ghi vào `audit.jsonl` trên laptop (đích, IP thật, số byte lên/xuống, thời gian, lý do).

### 7.2. Bộ domain được phép (allowlist)

Lấy từ `%AppData%\lawops\config.yaml` (tạo lần đầu với giá trị mặc định, đọc lại mỗi phiên, sai một khoá là báo lỗi). Mặc định: thời hạn 8 giờ, tự tắt sau 30 phút không có lưu lượng, bộ `base` (rỗng) + **bộ theo distro** (tự chọn theo `ID`/`ID_LIKE` trong `/etc/os-release` của server) + bộ thêm cho từng server (`hosts:`).

| Bộ | Domain | Cổng |
|---|---|---|
| ubuntu | archive.ubuntu.com, *.archive.ubuntu.com, security.ubuntu.com, ports.ubuntu.com | 80, 443 |
| debian | deb.debian.org, security.debian.org | 80, 443 |
| devuan | deb.devuan.org, pkgmaster.devuan.org | 80, 443 |
| ol (Oracle Linux) | yum.oracle.com, *.yum.oracle.com | 443 |
| rocky / almalinux / centos | *.rockylinux.org / *.almalinux.org / *.centos.org | 443 |
| rhel | cdn.redhat.com, subscription.rhsm.redhat.com | 443 |
| fedora | mirrors.fedoraproject.org, dl.fedoraproject.org, download.fedoraproject.org | 443 |
| opensuse / sles | download.opensuse.org, cdn.opensuse.org, *.opensuse.org / updates.suse.com, scc.suse.com | 80, 443 / 443 |
| alpine | dl-cdn.alpinelinux.org | 80, 443 |
| Chỉ thêm bằng tay: proxmox, ceph, docker, pypi | download.proxmox.com, enterprise.proxmox.com; download.ceph.com, quay.io; registry-1.docker.io, auth.docker.io, ...; pypi.org, files.pythonhosted.org | |

Ví dụ: Proxmox báo `ID=debian` nên chỉ có bộ `debian`; muốn tải từ download.proxmox.com phải thêm bộ `proxmox` cho server đó. Không có domain nào được phép thì app từ chối bật.

### 7.3. Bật Internet: từng bước

```mermaid
sequenceDiagram
  autonumber
  participant U as Bạn
  participant A as LawOps
  participant S as Server (sshd)
  participant G as proxy-guard (root)
  U->>A: Bấm Internet trên thanh trạng thái
  A->>A: Đọc config.yaml, chọn bộ domain, chọn module theo distro
  A->>S: Phiên sh -s (không sudo): kiểm tra guard đã cài, quyền file,<br/>sha256 khớp bản trong app, sudo -n -l có cho chạy không
  opt Chưa cài hoặc không dùng được
    A-->>U: Hỏi: Cài proxy-guard lên server? (liệt kê file sẽ cài)
    U-->>A: Cài đặt, rồi mật khẩu sudo (chỉ cho lệnh này, không lưu)
    A->>S: mktemp -d /tmp/proxy.XXXXXXXX, chép proxy-guard + install.sh + unit
    A->>S: sudo sh /tmp/proxy.X/install.sh (trong PTY), chờ PROXY-INSTALL-OK
    A->>S: rm -rf /tmp/proxy.X, kiểm tra lại
  end
  A->>S: tcpip-forward 127.0.0.1:cổng ngẫu nhiên (thử tối đa 5 cổng)
  A->>S: exec (không PTY): sudo -n /usr/local/sbin/proxy-guard start
  A->>G: Bắt tay qua stdin: v, session, port, token, ttl, apply, restart_ok, client, go
  G->>G: Kiểm tra chặt từng giá trị, khoá phiên (chỉ một phiên mỗi server)
  G->>G: Dọn phần sót của phiên cũ, kiểm tra cổng chỉ nghe ở 127.0.0.1
  G->>G: Dựng firewall trên lo (nft hoặc iptables), lỗi thì dừng hẳn
  G->>G: Áp dụng từng module, ghi manifest TRƯỚC mỗi thay đổi
  G-->>A: READY applied=firewall,shell,apt skipped=... expires=...
  A-->>U: Terminal in: Đã bật đến HH:MM, chỉ cho phép: các domain
  loop Trong phiên
    A->>G: hb mỗi 5 giây
    G->>G: Mỗi 20 giây kiểm tra firewall còn không, mất thì dựng lại
  end
  U->>A: Bấm tắt / đóng tab / hết hạn / rảnh 30 phút
  A->>G: stop
  G->>G: Hoàn tác theo manifest, mới nhất trước
  G-->>A: REVERTED ok
  A->>S: Đóng kênh, cancel-tcpip-forward
```

Chi tiết những bước quan trọng:

- **Kiểm tra guard** (chạy bằng user thường): `/usr/local/sbin/proxy-guard` phải là file thường, `root:root 755`, các thư mục cha thuộc root và không ai khác ghi được, **sha256 trùng đúng bản guard nhúng trong exe LawOps**, không còn file cũ `/usr/local/sbin/lawbridge-guard`, và `sudo -n -l` cho chạy `proxy-guard start`.
- **Bắt tay** (handshake): mỗi dòng `khóa=giá trị`, tối đa 32 dòng, mỗi dòng 1024 byte, khoá lạ/lặp/thiếu là từ chối, 30 giây không xong là huỷ. Guard không bao giờ `eval`. Cổng phải là 5 chữ số trong 20000-60999; token đúng 32 chữ-số; ttl 60-86400 giây; module phải nằm trong danh sách biết trước.
- **Chế độ chạy**: có systemd 239 trở lên thì guard chạy phiên trong unit tạm `proxy-session.service` qua `systemd-run --pipe --wait --collect -p RuntimeMaxSec=<ttl+15> -p KillMode=mixed -p ExecStopPost="/usr/local/sbin/proxy-guard revert"`. Không có (CentOS 7, Alpine/OpenRC, Devuan, container) thì chạy trực tiếp kèm một tiến trình canh `proxy-guard watch` tách riêng (`setsid`).
- **UID được phép**: `0`, UID của `_apt` (nếu có), UID của bạn (lấy từ `SUDO_UID`/`DOAS_USER`, app không gửi được giá trị này).
- **Firewall** (bắt buộc; không có nft hay iptables `-m owner` thì không có phiên, Alpine cần `apk add nftables` trước):

```
# nftables
table inet proxy_guard {
  chain output {
    type filter hook output priority 0; policy accept;
    oifname "lo" tcp dport <PORT> meta skuid != { 0,<uid _apt>,<uid của bạn> } reject with tcp reset
  }
}
# iptables (chỉ IPv4, vì forward là 127.0.0.1)
iptables -N PROXY_GUARD
iptables -A PROXY_GUARD -m owner --uid-owner <uid> -j RETURN      # mỗi UID được phép
iptables -A PROXY_GUARD -p tcp -j REJECT --reject-with tcp-reset
iptables -I OUTPUT 1 -o lo -p tcp --dport <PORT> --syn -j PROXY_GUARD
```

### 7.4. Những gì được đổi trên server để chương trình dùng proxy

URL proxy luôn là `http://proxy:<TOKEN>@127.0.0.1:<PORT>` (https đi qua CONNECT).

| Module | Distro | Thay đổi trong phiên |
|---|---|---|
| shell | mọi distro có `/etc/profile.d` | `/etc/profile.d/zz-proxy.sh` (0644, **không** có token) nạp `/run/proxy-guard/env.<uid>` (0400, chỉ chủ của nó đọc được) chứa `http_proxy`, `https_proxy`, `HTTP_PROXY`, `HTTPS_PROXY`, `no_proxy`, `NO_PROXY`. Chỉ shell đăng nhập mới nhận; shell đang mở thì chạy `. /etc/profile.d/zz-proxy.sh` (app nhắc lệnh này, không bao giờ in giá trị). Shell tương tác in `[proxy] internet via <IP laptop> until HH:MM` |
| apt | Debian, Ubuntu, Proxmox | `/etc/apt/apt.conf.d/99proxy` (0600 vì có token): `Acquire::http(s)::Proxy "<url>"`, và `DIRECT` cho các kho nội bộ (tên không có dấu chấm, IP riêng, hoặc tên phân giải ra IP riêng) đọc từ `sources.list`, `sources.list.d/*.list` và `*.sources`. Lệnh apt không sudo (apt list, apt-cache) không đọc được file này trong phiên |
| dnf / yum | EL 8-9, Fedora / EL 7 | Sao lưu `/etc/dnf/dnf.conf` hoặc `/etc/yum.conf` (trước khi chèn token), `chmod 600` trong phiên, chèn khối `# BEGIN proxy-guard <SID>` ... `# END proxy-guard <SID>` dưới `[main]` gồm `proxy=http://127.0.0.1:<PORT>`, `proxy_username=proxy`, `proxy_password=<TOKEN>`. Kho nội bộ trong `/etc/yum.repos.d/*.repo` được chèn `proxy=` (dnf) hoặc `proxy=_none_` (yum). Bỏ qua nếu `[main]` đã có proxy riêng |
| zypper / apk | SUSE / Alpine | Không ghi file (nếu ghi `/etc/sysconfig/proxy` sẽ lộ token). Các lệnh này lấy proxy từ biến môi trường, nên cần module shell, và app nhắc chạy từ shell root đăng nhập (`sudo -i`, `su -`) hoặc `sudo -E` |
| podman | có podman 3.2 trở lên | `/etc/containers/containers.conf.d/99-proxy.conf` (0600): biến proxy cho engine, và `http_proxy = false` để container mới không thừa hưởng một proxy sẽ chết khi hết phiên |
| docker / containerd | | **Chưa làm**: guard báo `not-supported-yet`, không restart dịch vụ nào, không ghi drop-in. GUI không bao giờ yêu cầu hai module này |

- `NO_PROXY` luôn có `localhost,127.0.0.1,::1`, rồi tên máy, `hostname -f`, mọi dải địa chỉ của các card trên server (từ `ip -o addr show`), và tên kho nội bộ của zypper/apk.
- Có SELinux thì chạy `restorecon -F` sau mỗi file ghi.
- Trên Proxmox, guard cảnh báo `pveam` không được hỗ trợ và **không bao giờ đụng tới `/etc/pve`**. Không có dịch vụ nào bị restart.
- Ghi file kiểu nguyên tử (file tạm cạnh đích rồi `mv`).

### 7.5. Tắt và hoàn tác

- **Manifest ghi trước** (`/var/lib/proxy-guard/manifest`, 0600): mỗi thay đổi được ghi một dòng `phiên|module|hành động|đường dẫn|quyền cũ|sha256 đã ghi|bản sao lưu`, có khoá và `sync` **trước khi** sửa thật.
- **Hoàn tác** đi từ dòng mới nhất về cũ nhất, không dừng giữa chừng:

| Hành động | Cách hoàn tác |
|---|---|
| `create` (tạo file) | File trong `/run/proxy-guard/` luôn xoá. File khác chỉ xoá nếu sha256 vẫn đúng như lúc ghi; ai đó đã sửa thì để nguyên và cảnh báo |
| `block` (chèn khối) | Chỉ xoá các dòng giữa `# BEGIN proxy-guard <SID>` và `# END proxy-guard <SID>`, giữ mọi sửa đổi khác, giữ chủ và quyền |
| `chmod` | Trả quyền cũ |
| `mkdir` | `rmdir` nếu rỗng |
| `fw` | `nft delete table inet proxy_guard`, hoặc gỡ chain `PROXY_GUARD` |

- Xong thì xoá `/run/proxy-guard/env.*`, file phiên, trả `REVERTED ok`. Lưu ý: `ok` nghĩa là đã xử lý hết các dòng manifest; file bị người khác sửa được để nguyên kèm dòng cảnh báo `WARN`.
- Bản sao lưu trong `/var/lib/proxy-guard/backup/<phiên>/` được giữ 30 ngày.

**Khi có sự cố** (guard tự lo, không cần laptop):

| Chuyện xảy ra | Kết quả |
|---|---|
| Đóng tab, kết nối lại, sửa thông tin kết nối, thoát app | App tắt Internet **trước** khi đóng SSH, chờ tối đa 10 giây |
| App bị tắt ngang, laptop ngủ, mất mạng | Guard thấy stdin đóng (`eof`) hoặc 20 giây không có `hb` (`no-heartbeat`): hoàn tác toàn bộ |
| Tiến trình guard bị giết | systemd: `ExecStopPost=proxy-guard revert` chạy. Không systemd: tiến trình `watch` thấy guard chết, hoàn tác |
| Hết hạn (mặc định 8 giờ, tối đa 24 giờ) | Guard và app cùng kiểm tra mỗi giây; thêm chốt chặn `RuntimeMaxSec` (systemd) hoặc `watch` gửi TERM rồi KILL |
| Rảnh 30 phút (không có lưu lượng qua proxy) | App gửi `stop` |
| Ai đó xoá rule firewall trong phiên | Dựng lại trong 20 giây; không được thì kết thúc phiên |
| Server khởi động lại giữa phiên | `/run` và rule firewall mất; lúc khởi động `proxy-guard sweep --boot` hoàn tác phần trong `/etc` theo manifest. Gắn bằng `proxy-sweep.service` (systemd, chạy trước `apt-daily` và `dnf-makecache`), hoặc `/etc/init.d/proxy-sweep` (OpenRC), hoặc `/etc/cron.d/proxy-sweep` (`@reboot`) |
| Phiên cũ còn sót | Mỗi phiên mới luôn dọn sạch phần sót trước khi áp dụng; `lawops sweep <host>` dọn bằng tay |

### 7.6. Cài và gỡ proxy-guard

Cài (một lần cho mỗi server, cần mật khẩu sudo một lần), `install.sh` chạy bằng root:

1. Kiểm tra: là root, tên user hợp lệ, có sudo (khi đó cần `visudo`) hoặc doas, có `flock awk sed sha256sum install mktemp`.
2. Nếu có bản cũ `lawbridge-guard`: chạy `sweep` của nó, tắt `lawbridge-sweep.service`, xoá `/etc/sudoers.d/lawbridge`, `/var/lib/lawbridge`, `/run/lawbridge`.
3. Chép guard vào `/usr/local/sbin/proxy-guard.new` (root:root 0755), **kiểm tra sha256 của bản thuộc root**, rồi đổi tên vào chỗ.
4. Quyền sudo hẹp, `/etc/sudoers.d/proxy-guard` (0440, kiểm tra bằng `visudo -cf` trước khi đặt vào):

```
Defaults!/usr/local/sbin/proxy-guard !requiretty
<user> ALL=(root) NOPASSWD: /usr/local/sbin/proxy-guard start, /usr/local/sbin/proxy-guard status, /usr/local/sbin/proxy-guard sweep
```

   Chỉ đúng ba lệnh đó, không tham số khác. Với sudo-rs (Ubuntu mới) từ chối dòng `Defaults` thì bỏ dòng đó. Không có sudo mà có doas: `permit nopass <user> as root cmd /usr/local/sbin/proxy-guard args start` (và `status`, `sweep`) trong `/etc/doas.d/proxy-guard.conf` hoặc khối riêng cuối `/etc/doas.conf`, kiểm tra bằng `doas -C`.
5. Gắn dọn dẹp lúc khởi động: `proxy-sweep.service` (systemd), hoặc OpenRC, hoặc cron `@reboot`.
6. Tạo `/var/lib/proxy-guard` (0700), in `PROXY-INSTALL-OK`.

Gỡ: menu chuột phải của tab "Gỡ proxy-guard khỏi server..." (khi Internet đang tắt) hoặc `lawops uninstall`. `uninstall.sh` chạy `proxy-guard sweep` (từ chối nếu đang có phiên), gỡ hook khởi động, xoá `/etc/sudoers.d/proxy-guard` (cả file), quy tắc doas, `/usr/local/sbin/proxy-guard`, `/var/lib/proxy-guard`, `/run/proxy-guard`.

### 7.7. Dấu vết của tính năng Internet trên server

- Cài cố định: `/usr/local/sbin/proxy-guard`, `/etc/sudoers.d/proxy-guard` (hoặc quy tắc doas), `proxy-sweep` (unit / init script / cron), `/var/lib/proxy-guard/`.
- Trong phiên: `/run/proxy-guard/*`, các file và khối ở mục 7.4, bảng nft `inet proxy_guard` hoặc chain iptables `PROXY_GUARD`, unit tạm `proxy-session.service`.
- Log: `logger -t proxy-guard -p authpriv.notice` (bắt đầu phiên, firewall, module đã áp dụng, mọi cảnh báo và lỗi, hoàn tác, sweep). Không dòng nào có token.
- Tên đều chung chung (`proxy-guard`, `proxy-sweep`, `zz-proxy.sh`, `99proxy`, `99-proxy.conf`, `proxy-session`, `proxy_guard`, `PROXY_GUARD`, user proxy `proxy`). Không có chữ "lawops".

## 8. Cửa sổ công cụ: nổi, thu nhỏ, tách ra

Code: phần "tool windows" trong [app.js](../cmd/lawops-gui/frontend/app.js) (`TOOL_WINS`, `openTool`, `popOut`, `followPop`, `dockBack`, `popGone`).

```mermaid
stateDiagram-v2
  [*] --> TrongApp: bấm thẻ công cụ (openTool)
  TrongApp --> ThuNho: nút trừ hoặc bấm tên ở dock
  ThuNho --> TrongApp: bấm tên ở dock
  TrongApp --> CuaSoRieng: nút Tách ra, hoặc kéo lệch ra khỏi khung app
  CuaSoRieng --> TrongApp: nút Đưa về trong app
  CuaSoRieng --> [*]: đóng cửa sổ riêng (công cụ đóng theo)
  CuaSoRieng --> TrongApp: đóng cửa sổ riêng lúc công cụ đang chạy dở
  TrongApp --> [*]: Esc, nút X, đóng tab
```

- Mỗi công cụ có **một** cửa sổ, gắn với server của tab lúc mở (tên server hiện dưới tiêu đề). Riêng "Chạy lệnh" không gắn tab nào. Cửa sổ là `<dialog>` không modal (`show()`), nên terminal phía sau vẫn gõ được và mở được nhiều công cụ cùng lúc.
- **Trong app**: kéo thanh tiêu đề để di chuyển, kéo góc để đổi cỡ (tối thiểu 520x300), bấm vào là lên trên cùng. Cửa sổ mới mở nằm gọn trong khung app, xếp lệch nhau 28 px.
- **Dock** ở thanh trạng thái: mỗi cửa sổ đang mở một nút; bấm cửa sổ trên cùng thì thu nhỏ, bấm cái khác thì đưa lên.
- **Mở công cụ đang mở cho server khác**: hỏi rồi chuyển cửa sổ sang server mới (việc dở trong cửa sổ đó bị bỏ). Công cụ đang bận thì không chuyển được.
- **Đóng**: Esc hoặc X chạy cùng một đường "huỷ" như nhau; công cụ đang bận có thể từ chối đóng, hoặc hỏi trước nếu có thay đổi chưa lưu (Cấu hình mạng, Chạy lệnh). Đóng xong, Go được báo `XxxClose`, và nếu là công cụ cuối cùng dùng root shell thì root shell đóng (mục 4).
- **Tách ra cửa sổ riêng** (`popOut`):
  1. Nút "Tách ra" ở thanh tiêu đề, hoặc kéo cửa sổ lệch ra khỏi khung app (quá 6 px và lệch hơn vị trí hiện tại): tách ngay, không cần thả chuột.
  2. `window.open('', 'lo-<id>', 'popup,...')` mở một cửa sổ popup trống (`about:blank`, cùng nguồn với app). Toàn bộ CSS được chép vào dạng chữ, bộ icon SVG được nhân bản.
  3. Chính phần tử `<dialog>` của công cụ, cùng các hộp con của nó (xem trước mạng, nới ổ đĩa, xem trước tường lửa, tạo user, đặt mật khẩu, xoá user), được **chuyển** sang trang popup. Code vẫn chạy ở trang chính, nên mọi lệnh gọi Go, sự kiện, trạng thái giữ nguyên. Hàm `$()` tìm cả trong các popup.
  4. Thông báo nhỏ và hộp xác nhận/nhập liệu hiện ở cửa sổ đang có focus.
  5. Khi tách bằng cách kéo, popup chạy theo chuột (`moveTo`) tới lúc thả.
  6. "Đưa về trong app" chuyển phần tử về trang chính, đóng popup. Đóng popup bằng nút X của Windows: công cụ đóng như Esc; nếu công cụ đang chạy dở và từ chối đóng thì nó quay về trong app kèm thông báo.
  7. Đóng app thì mọi popup đóng theo.
- Giới hạn: popup là cửa sổ popup mặc định của WebView2, nên có thanh tiêu đề sáng màu và thanh địa chỉ "about:blank" chỉ đọc. Code của popup chạy trên trang chính, nên khi thu nhỏ cửa sổ LawOps chính, các bộ hẹn giờ (đồng hồ ở công cụ Giờ, làm mới danh sách tunnel) có thể chậm lại.

## 9. Dữ liệu lưu trên máy Windows

Thư mục dữ liệu: `%AppData%\lawops` (ví dụ `C:\Users\<bạn>\AppData\Roaming\lawops`), tạo lúc khởi động. GUI và CLI dùng chung. Lần đầu chạy, nếu chưa có `lawops` mà có `%AppData%\lawbridge` (tên cũ) thì thư mục cũ được đổi tên thành `lawops`; đổi tên lỗi thì chỉ chép các file ở cấp trên cùng ([appdir.go](../internal/appdir/appdir.go)). Gỡ cài đặt **không** xoá thư mục này. Nút "Thư mục dữ liệu" ở cuối danh sách server mở nó trong Explorer.

| File / thư mục | Nội dung |
|---|---|
| `sessions.json` | Server đã lưu: id, tên, host, port, user, đường dẫn key (tuỳ chọn), jump (tuỳ chọn). **Không có mật khẩu.** Ghi kiểu nguyên tử (file tạm, fsync, đổi tên); không ghi đè file hỏng hay file của bản mới hơn |
| `scripts.json` | Script đã lưu của công cụ Chạy lệnh: tên (không trùng), nội dung (tối đa 256 KiB), có dùng sudo không |
| `tunnels.json` | Tunnel đã lưu theo server. Xoá server thì tunnel của nó cũng bị xoá |
| `known_hosts` | Host key bạn đã tin tưởng (do LawOps ghi) |
| `config.yaml` | Cài đặt tính năng Internet: thời hạn mặc định (8 giờ), tự tắt khi rảnh (30 phút), các bộ allowlist domain theo distro/server, giới hạn tốc độ. Tạo lần đầu bật Internet, không bao giờ ghi đè |
| `audit.jsonl` (+ `.1` tới `.5`) | Nhật ký **chỉ của tính năng Internet**: bắt đầu/kết thúc phiên, từng yêu cầu qua proxy, yêu cầu bị chặn, kết quả hoàn tác. Xoay vòng ở 50 MB. Không ghi token phiên. Đăng nhập SSH, lệnh gõ, thao tác file, công cụ, sudo **không** được ghi ở đây |
| `error.log` | Lỗi lúc khởi động, lỗi mở nhật ký |
| `run\` | File điều khiển phiên `lawops connect` của CLI |
| `webview\` | Dữ liệu WebView2. localStorage chỉ giữ tuỳ chọn giao diện: cỡ chữ terminal, key của kết nối nhanh (đường dẫn), server dùng gần đây, ẩn/hiện cột trái, 12 địa chỉ gõ gần nhất, thư mục tải về, bản cập nhật đã bỏ qua |

Chỉ đọc, không bao giờ sửa: `%USERPROFILE%\.ssh\config` (và file nó `Include`), `%USERPROFILE%\.ssh\known_hosts`, các key `id_ed25519`, `id_ecdsa`, `id_rsa` và key bạn chọn.

## 10. Dấu vết để lại trên server

Bảng gom lại tất cả những gì LawOps có thể để lại trên một server. Tên dùng trên server đều chung chung; **không đâu có chữ "lawops"** (riêng bước cài guard có dọn các tên `lawbridge-*` của bản rất cũ).

| Chức năng | Tiến trình trong lúc dùng | File / cấu hình có thể bị đổi | Còn lại sau khi dùng | Log hệ thống |
|---|---|---|---|---|
| Kết nối, terminal | sshd + shell đăng nhập của bạn | Không | Không | Nhật ký đăng nhập của sshd (`auth.log`/`secure`/journal), `wtmp`, `lastlog` như mọi client SSH; ident client `SSH-2.0-Go` |
| Trình duyệt file | `sftp-server` (user, hoặc root qua sudo) | File bạn upload, sửa, đổi tên, xoá | Đúng những thay đổi đó | sudo ghi dòng lệnh tìm `sftp-server` khi dùng "bằng root" |
| Root shell của công cụ | Một `sh -s` chạy bằng root, sống tới khi đóng công cụ cuối cùng của tab | Không tự nó | Không | sudo ghi một dòng `sh -c "echo ROOT-READY >&2; exec sh -s"`; script đi qua stdin nên không vào log sudo (trừ khi server bật ghi I/O sudo hoặc auditd) |
| Tổng quan | `sh -s` 1-2 giây | Không | Không | Không |
| Service & log | (qua root shell) | Trạng thái service; file tạm `mktemp` của `quiet()` (xoá ngay) | Trạng thái start/stop/enable/disable bạn chọn | Journal ghi việc start/stop như bình thường |
| Cấu hình mạng | `/tmp/netcfg.XXXXXXXX/run.sh` chạy bằng `setsid` | File cấu hình mạng của backend (mục 6.3) | Cấu hình mới; thư mục `/tmp/netcfg.*` (tự xoá ở lần đọc sau nếu cũ hơn 10 phút) | Log của NetworkManager/networkd... |
| Kiểm tra mạng | `bash -s`/`sh -s` + ping, curl, dig... | Không | Không | Không |
| Chạy lệnh | `bash -s`/`sh -s` (user hoặc sudo) + script của bạn | Tuỳ script | Tuỳ script | sudo ghi dòng `sh -c "echo RUN-READY..."` khi dùng sudo |
| Ổ đĩa & LVM | (qua root shell) | Bảng phân vùng (growpart), PV/LV metadata, filesystem lớn hơn; ghi vào sysfs để quét lại | Dung lượng mới | Thông báo kernel về đổi cỡ đĩa |
| Tên máy & giờ | (qua root shell) | `/etc/hosts` (+`.bak`), `/etc/hostname`, `/etc/localtime`, `/etc/timezone`, cấu hình chrony/ntp (+`.bak`, khối `# BEGIN ntp-servers`), `timesyncd.conf.d/ntp-servers.conf`, `/etc/conf.d/ntpd` (+`.bak`), đồng hồ | Các thay đổi đó và các file `.bak` | Journal của hostnamed/timedated, chrony |
| SSH tunnel | Không (sshd tự nối) | Không | Không | sshd có thể ghi kênh forward tuỳ mức log |
| Tường lửa | `watch.sh` (unit tạm `fw-rollback-XXXXXX`, hoặc tiến trình `setsid`/`nohup`) trong 60 giây | Quy tắc tường lửa; khi Giữ: `/etc/nftables.d/zz-*.nft` + một dòng `include` trong file chính, hoặc file lưu của iptables | `/run/fw-rollback.log`, `/run/fw-rollback.last` (mất khi khởi động lại) | Journal ghi unit tạm |
| User & SSH key | (qua root shell) | `/etc/passwd`, `/etc/shadow`, `/etc/group`, `/etc/gshadow`, `authorized_keys` (+`.bak`), `/etc/sudoers.d/90-user-<tên>`, thư mục home | Các thay đổi đó | Log của useradd/usermod/chpasswd (auth/secure) |
| Internet | `proxy-guard` (unit tạm `proxy-session.service` hoặc tiến trình + `watch`), cổng forward ngược trên `127.0.0.1` | Mục 7.4: `/etc/profile.d/zz-proxy.sh`, `/run/proxy-guard/env.<uid>`, `/etc/apt/apt.conf.d/99proxy`, khối trong `dnf.conf`/`yum.conf` và `*.repo`, `containers.conf.d/99-proxy.conf`; bảng nft `inet proxy_guard` hoặc chain `PROXY_GUARD` | Cài cố định: `/usr/local/sbin/proxy-guard`, `/etc/sudoers.d/proxy-guard`, `proxy-sweep`, `/var/lib/proxy-guard/` (manifest, bản sao lưu 30 ngày). Mọi thứ trong phiên được hoàn tác | `logger -t proxy-guard` (authpriv) |

Những thứ LawOps **không bao giờ** làm trên server: cài agent hay daemon thường trực (ngoài `proxy-guard` khi bạn đồng ý), bật forward ngược ra `0.0.0.0`, sửa `GatewayPorts`, sửa `sshd_config`, đụng vào `/etc/pve`, restart dockerd/containerd hay pve/corosync/ceph tự động, lưu mật khẩu.

## 11. CLI lawops

Ngoài app có giao diện, mỗi bản phát hành kèm `lawops-cli-windows-amd64.exe` / `-arm64.exe` (trình cài đặt không cài CLI). CLI dùng chung thư mục dữ liệu, known_hosts và `~/.ssh/config` với app, và chủ yếu phục vụ tính năng Internet. Code: [internal/cli/](../internal/cli/).

- Cú pháp chung: `lawops <lệnh> <host> [cờ]`. `<host>` là `user@host[:port]` hoặc alias trong `~/.ssh/config` (thiếu user thì lấy tên user Windows). Cờ đặt ở đâu cũng được. Ctrl+C huỷ.
- Hỏi trên console: mật khẩu, passphrase, câu hỏi keyboard-interactive, mật khẩu sudo (gõ không hiện chữ). Server mới: in vân tay SHA256 và lệnh `ssh-keygen` để so, **phải gõ đúng `yes`** mới tin tưởng. Host key đổi: từ chối, không có cờ bỏ qua.
- Mã thoát: 0 thành công, 1 lỗi, 2 sai cú pháp.

| Lệnh | Việc làm |
|---|---|
| `install <host> [--jump h]` | Kiểm tra guard; chưa có hoặc hỏng thì cài (hỏi mật khẩu sudo một lần), kiểm tra lại, in những gì đã cài: `/usr/local/sbin/proxy-guard`, `/etc/sudoers.d/proxy-guard`, `proxy-sweep.service` |
| `uninstall <host> [--jump h]` | Hoàn tác phần còn sót của phiên cũ, rồi gỡ guard, quy tắc sudoers và unit |
| `connect <host> [cờ]` | Mở một phiên Internet cho server và giữ tới khi bạn bấm Ctrl+C, chạy `lawops stop`, hết hạn hoặc rảnh quá lâu (mục 7). Cờ: `--profile a,b` (thêm bộ domain), `--apply shell,apt,dnf,yum,podman,docker,containerd` (chọn module), `--no-shell` (chỉ bỏ module shell: không đặt biến proxy cho shell đăng nhập), `--yes-restart-docker` (bắt buộc khi chọn module docker/containerd; hai module này chưa làm, guard báo `not-supported-yet`), `--ttl` (1 phút tới 24 giờ, mặc định 8 giờ), `--idle` (mặc định 30 phút, 0 là không bao giờ), `--jump`. Thoát mã 0 chỉ khi guard xác nhận đã hoàn tác |
| `stop <host>` | Dừng phiên `connect` đang chạy ở cửa sổ khác: đọc file điều khiển trong `run\`, gửi lệnh dừng qua `127.0.0.1:<cổng>` kèm mã bí mật 32 byte |
| `status <host>` | Distro, trạng thái guard (chưa cài / hỏng / sudo không cho / đã cài), phiên hiện tại, phần còn sót |
| `sweep <host>` | Dọn phần còn sót của phiên cũ; từ chối nếu đang có phiên chạy |
| `log [--host h] [--since 1h\|2026-12-11[T15:04]] [--json]` | Đọc nhật ký Internet `audit.jsonl` (cả các file đã xoay vòng), mỗi sự kiện một dòng |
| `profiles` | Liệt kê các bộ domain (allowlist), bộ mặc định, theo server, dải IP cho phép, thời hạn mặc định |
| `version` | Phiên bản |

Kênh điều khiển của `connect`: file `run\<host>.json` (quyền 0600) chứa cổng và mã bí mật; cổng chỉ nghe ở `127.0.0.1`; mã so sánh theo thời gian hằng. Chạy `connect` lần hai cho cùng server bị từ chối khi phiên đầu còn trả lời.

## 12. Cập nhật, cài đặt, phát hành

### 12.1. Hỏi cập nhật khi có bản mới

Code: [internal/update/update.go](../internal/update/update.go), [cmd/lawops-gui/update.go](../cmd/lawops-gui/update.go), `update-dialog` trong app.js, [installer/LawOps.iss](../installer/LawOps.iss).

```mermaid
sequenceDiagram
  autonumber
  participant A as LawOps
  participant GH as GitHub
  participant TMP as %TEMP%\LawOps-update
  participant SET as LawOps-Setup.exe
  A->>A: 8 giây sau khi mở, rồi 6 giờ một lần, hoặc bấm số phiên bản
  A->>GH: GET api.github.com/repos/lawless0910/LawOps/releases/latest<br/>(User-Agent LawOps-updater, không gửi gì về máy hay người dùng)
  GH-->>A: Tag, ghi chú phát hành, danh sách file
  alt Bản này không phải X.Y.Z (bản build thử)
    A->>A: Không hỏi gì
  else Có bản mới hơn
    A->>A: Hộp Có bản LawOps mới: ghi chú, cảnh báo số phiên SSH sẽ đóng
    alt Bản cài bằng Setup (có unins000.exe cạnh exe)
      A->>GH: Tải SHA256SUMS và LawOps-Setup-X.Y.Z.exe<br/>(chỉ nhận URL github.com/lawless0910/LawOps/releases/download/)
      GH-->>TMP: File cài đặt (tối đa 300 MB, thanh tiến độ)
      A->>A: So SHA256 với SHA256SUMS. Sai thì xoá, báo lỗi
      A->>SET: Chạy /SILENT /SUPPRESSMSGBOXES /NOCANCEL /update=1, rồi tự thoát
      SET->>SET: Chờ LawOps thoát hẳn (mutex, tối đa 60 giây), cài đè cùng chế độ cũ
      SET->>A: Mở lại LawOps
    else Bản portable
      A->>A: Nút Mở trang tải về (chỉ mở trang GitHub của LawOps)
    end
  end
```

- So phiên bản theo `X.Y.Z` (bỏ chữ `v`; bản `v0.1.4-3-gabc` tính là 0.1.4). Bản build thử ("dev") không bao giờ được coi là cũ.
- "Bỏ qua bản này": kiểm tra tự động không hỏi lại bản đó nữa; bấm tay vẫn hiện.
- Kiểm tra SHA256 bảo vệ khỏi file tải hỏng hoặc tải nhầm chỗ, không bảo vệ khỏi một bản phát hành bị chiếm quyền (file và checksum cùng một nơi; exe chưa ký số).

### 12.2. Trình cài đặt (Inno Setup)

- Mặc định cài **cho riêng bạn**, không cần quyền admin: `%LocalAppData%\Programs\LawOps`. Hộp đầu tiên cho chọn cài cho mọi người (cần admin, vào `Program Files\LawOps`). Cài im lặng: `/VERYSILENT /CURRENTUSER` hoặc `/ALLUSERS`.
- Cài: `LawOps.exe` (bản x64 hoặc ARM64 theo máy), `THIRD_PARTY_NOTICES.txt`, lối tắt Start Menu, tuỳ chọn lối tắt màn hình nền, trình gỡ `unins000.exe`.
- AppId giữ nguyên từ thời LawBridge, nên bản cài mới **nâng cấp tại chỗ** bản LawBridge cũ; `LawBridge.exe` và lối tắt cũ bị xoá. Thư mục dữ liệu do app tự chuyển khi chạy lần đầu (mục 9).
- Không cho cài hay gỡ khi LawOps (hoặc LawBridge) đang chạy (nhận ra bằng mutex `LawOps.App`).
- Gỡ cài đặt: xoá file và lối tắt; **giữ** `%AppData%\lawops`.
- Giao diện cài đặt tiếng Việt, cần Windows 10 trở lên.

### 12.3. Build và phát hành

- `scripts\build.ps1`: build CLI cho mọi kiến trúc và GUI cho Windows x64/ARM64 (`CGO_ENABLED=0`, gắn phiên bản lấy từ `git describe`), sinh `THIRD_PARTY_NOTICES.txt` từ giấy phép của mọi thư viện, dịch trình cài đặt bằng Inno Setup, sinh `HUONG-DAN-SU-DUNG.txt` từ `installer/setup-guide.txt`, ghi `dist\SHA256SUMS`.
- `scripts\release.ps1 -Version X.Y.Z -NotesFile ghi-chu.md`: kiểm tra cây git sạch, đang ở `main`, đã push, tag chưa có, phiên bản lớn hơn bản mới nhất; build; nén bản portable; tạo GitHub Release `vX.Y.Z` kèm: `LawOps-Setup-X.Y.Z.exe`, `LawOps-X.Y.Z-portable.zip`, hai file CLI, `HUONG-DAN-SU-DUNG.txt`, `SHA256SUMS`. Tên `LawOps-Setup-*.exe` và `SHA256SUMS` không được đổi vì bản cũ dựa vào chúng để tự cập nhật.

## 13. Nguyên tắc an toàn trong code

| Nguyên tắc | Cách code bảo đảm |
|---|---|
| Không lưu mật khẩu | Mật khẩu SSH, passphrase, mật khẩu sudo chỉ đi từ hộp hỏi vào đúng chỗ cần (SSH, stdin của sudo) rồi bỏ. `sessions.json` không có trường mật khẩu. Mật khẩu đặt cho user trên server dùng một lần, ô nhập bị xoá ngay |
| Host key lệch thì từ chối | Không có cờ hay nút bỏ qua (mục 3.3). Áp dụng cả cho jump host |
| Không để file cấu hình SSH chạy lệnh local | `ProxyCommand` bị từ chối, `Match exec` coi như không khớp |
| Chỉ nghe trên 127.0.0.1 | Tunnel, cổng điều khiển CLI: `127.0.0.1` cố định trong code. Internet: forward ngược bind `127.0.0.1` **trên server**; không bao giờ `0.0.0.0`, không bật GatewayPorts |
| Giá trị người dùng không thành lệnh | Kiểm tra regex ở giao diện và ở Go, rồi đặt trong nháy đơn shell. Script gửi qua stdin, không ghép vào dòng lệnh |
| Root có giới hạn | Root shell chỉ mở khi bạn mở công cụ cần root và nhập mật khẩu; đóng khi công cụ cuối cùng đóng. Internet dùng quy tắc sudoers chỉ cho đúng 3 lệnh của guard |
| Đọc lại trước khi sửa | Mạng, tường lửa, ổ đĩa: so phiên bản (sha256) giữa lúc xem trước và lúc làm; khác thì từ chối. Giờ, user: sinh script từ lần đọc mới nhất |
| Không tự khoá mình ra ngoài | Tường lửa: mô phỏng quy tắc với kết nối SSH đang dùng, tự thêm quy tắc SSH khi bật; tự hoàn tác sau 60 giây. Mạng: cảnh báo khi sửa card đang chở SSH. User: không khoá/xoá/bỏ sudo của root và chính bạn, không xoá key cuối cùng của bạn. Tên máy: sửa `/etc/hosts` trước để sudo còn chạy |
| Chỉ nới, không phá | Ổ đĩa không tạo, format, xoá hay thu nhỏ |
| Sửa có đường lui | `.bak` cho `/etc/hosts`, cấu hình NTP, `authorized_keys`; ghi file kiểu file tạm rồi đổi tên; sudoers kiểm tra bằng `visudo -cf` trước khi đặt vào; Internet ghi manifest trước rồi mới sửa, hoàn tác theo manifest |
| Không đụng hạ tầng nhạy cảm | Không sửa `/etc/pve`, không đổi tên node Proxmox, không tự restart dockerd/containerd/pve/corosync/ceph. Service & log chỉ cảnh báo khi bạn tự chọn thao tác trên các service này |
| Không lộ bí mật | Không in giá trị biến proxy hay token; audit không ghi token; file chứa token trên server có quyền 0600/0400 |
| Không có tên app trên server | Mọi tên file, unit, chain, dấu hiệu đều chung chung; test kiểm tra không có "lawops"/"lawbridge" |
| Cập nhật kiểm chứng được | Chỉ tải từ `github.com/lawless0910/LawOps/releases/download/`, so SHA256 với `SHA256SUMS` trước khi chạy |

## 14. Giới hạn đã biết và chỗ lệch với SPEC

### 14.1. Lỗi đã xác nhận: mã thoát đọc về luôn là 0

Root shell bọc mỗi script thành `( script ) </dev/null 2>&1; echo; echo END-<hex> $?` ([net.go:70](../internal/desktop/net.go#L70)). Các thao tác của Service & log, Ổ đĩa, Tên máy & giờ, User & SSH key còn thêm `echo; echo @@rc $?` ([sysinfo.go:149](../internal/desktop/sysinfo.go#L149), [disk.go:42](../internal/desktop/disk.go#L42), [timehost.go:95](../internal/desktop/timehost.go#L95), [users.go:119](../internal/desktop/users.go#L119)). Trong shell, `$?` lúc đó là mã của lệnh `echo` ngay trước, **luôn là 0**, chứ không phải mã của script. Đã thử trên máy dev:

```sh
$ sh -c '( exit 3 ) </dev/null 2>&1; echo; echo END-x $?'
END-x 0
$ sh -c '( exit 3 ) </dev/null 2>&1; r=$?; echo; echo END-x $r'
END-x 3
```

Test không bắt được vì shell giả trong test tự in `@@rc 1`.

| Công cụ | Hậu quả |
|---|---|
| Service & log | Thao tác lỗi vẫn báo "Đã restart X." và không hiện thông báo lỗi của systemctl. Trạng thái đọc lại vẫn đúng |
| Ổ đĩa & LVM | Bước lỗi vẫn hiện ✓, các bước sau vẫn chạy. Dòng "Xong" lấy từ lần đọc lại nên vẫn cho thấy cỡ thật |
| Tên máy & giờ, User & SSH key | Dòng trạng thái báo "xong"; output thô ở "Kết quả lần làm gần nhất" vẫn có thông báo lỗi; lần đọc lại cho thấy trạng thái thật |
| Mọi lệnh qua root shell | Lỗi "lệnh trên server dừng với mã N" không bao giờ xuất hiện |
| Không ảnh hưởng | Tường lửa (dựa vào `@@done`/`@@failed`), Cấu hình mạng (dựa vào `NETCFG-OK`), Chạy lệnh và Kiểm tra mạng (lấy mã thoát thật của phiên SSH) |

Cách sửa: lưu mã ngay sau script (`r=$?; echo; echo @@rc $r`). Nhưng phải rà từng script thao tác: script nào kết thúc bằng một lệnh trả khác 0 dù đã làm xong (ví dụ `[ -f /etc/sysconfig/clock ] && sed ...` trên máy không có file đó) sẽ bị báo lỗi oan sau khi sửa.

### 14.2. Điểm yếu và giới hạn khác (đọc từ code)

**SSH, app**
- Mutex `LawOps.App` không chặn mở hai bản app cùng lúc; hai bản dùng chung file dữ liệu, bản ghi sau thắng.
- `audit.jsonl` chỉ ghi tính năng Internet; đăng nhập, lệnh, thao tác công cụ không được ghi ở máy bạn.
- Cập nhật: SHA256 chống file hỏng, không chống bản phát hành bị chiếm quyền (exe chưa ký số).
- File bằng root: luôn gọi sudo (không thử `id -u` trước); tiền tố `LC_ALL=C sudo ...` có thể lỗi nếu login shell là csh; dash báo "sudo: not found" kiểu khác nên không được dịch.
- Tính năng Internet nối ra thẳng từ máy bạn, không dùng proxy hệ thống của Windows (chỉ biến `HTTPS_PROXY` được dùng cho việc kiểm tra cập nhật).

**Root shell và công cụ**
- Chỉ hỗ trợ sudo, không doas/su (trừ cài guard của Internet có doas). Server chỉ có doas thì phải đăng nhập bằng root.
- Mật khẩu sudo phải gõ trong thời hạn của thao tác đầu tiên: 1 phút với Tên máy & giờ, User & SSH key; 3 phút với Service & log, Cấu hình mạng.
- Nút X trên thanh tiêu đề đóng cửa sổ thẳng (form `method=dialog`) chứ không qua đường "huỷ" như Esc; với Tường lửa, Ổ đĩa, Tên máy & giờ, User có thể đóng được cả khi đang bận (suy ra từ code, chưa chạy thử). Với Tường lửa, đóng lúc đang chờ xác nhận nghĩa là server tự hoàn tác khi hết 60 giây.
- Service & log: không cấm stop/disable sshd hay dịch vụ mạng, chỉ cảnh báo. Câu xác nhận luôn viết "systemctl" kể cả trên OpenRC/SysV; thẻ công cụ ghi "service systemd".
- Cấu hình mạng: **không có tự hoàn tác theo giờ** như tường lửa. Lỗi ở bước Post (`netplan apply`, `nmcli up`...) dừng lại và giữ file mới, không trả file cũ; không giữ bản sao lưu sau khi xong; NetworkManager không có bước Verify; `networkctl reload` không phải chạy thử.
- Tường lửa: giữ một thay đổi còn treo từ lần chạy app trước thì không lưu cho lần khởi động sau; hoàn tác iptables trả lại toàn bộ bản `iptables-save` (cả chain của chương trình khác tại thời điểm chụp); khởi động lại server trong 60 giây thì quy tắc cũ quay lại; đồng hồ đếm ngược ở app và ở server lệch nhau vài giây.
- User & SSH key: ngưỡng tài khoản hệ thống uid < 1000 cố định (không đọc `/etc/login.defs`); chỉ đọc dòng `allowusers` cuối cùng của `sshd -T` (có thể sai khi AllowUsers có nhiều tên, chưa kiểm chứng); "Mở khoá" chỉ hiện với tài khoản hết hạn, tài khoản bị `passwd -l` thì không có nút; nhận biết sudo là ước lượng (không xét alias).

**Internet**
- Module docker/containerd chưa làm (guard báo `not-supported-yet`); `restart_ok` chưa dùng.
- `REVERTED ok` nghĩa là đã xử lý hết các dòng manifest, không phải mọi file đều được trả lại (file bị người khác sửa được để nguyên kèm cảnh báo).
- Gỡ guard xoá cả file `/etc/sudoers.d/proxy-guard`, kể cả dòng của user khác nếu có.
- Thời hạn phía app tính theo đồng hồ máy bạn.

### 14.3. Chỗ code khác SPEC

| SPEC nói | Code làm |
|---|---|
| Thứ tự xác thực: agent trước | Key file trong cấu hình → agent → key mặc định |
| Server mới: gõ "yes" để tin host key | CLI gõ `yes`; GUI là nút bấm |
| Thư mục dữ liệu `~/.config/lawops`, `~/.local/state` | `%AppData%\lawops` cho mọi thứ |
| `guard_sha256` trong cấu hình | Chưa làm; YAML chặt sẽ từ chối khoá này |
| `lawops connect` mở shell tương tác | Không mở shell; `--no-shell` chỉ bỏ module shell |
| `--apply` nhận mọi module | CLI nhận `shell,apt,dnf,yum,podman,docker,containerd` (không nhận zypper/apk) |
| Chain iptables tên theo app | `PROXY_GUARD` (đúng quy tắc không để tên app trên server) |
| `RuntimeMaxSec` = thời hạn | `ttl + 15` giây |
| Tự sửa firewall mỗi 30 giây | Mỗi 20 giây |
| Chế độ "legacy" trong TODO.md | TODO.md đã cũ ở mục này (dòng 11-12, 15); ánh xạ `no_systemd` trong GUI không còn dùng và thông báo của nó sai |

