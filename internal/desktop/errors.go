package desktop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"regexp"
	"strings"

	"github.com/lawless0910/LawBridge/internal/sshx"
	"golang.org/x/crypto/ssh"
)

var attemptedMethods = regexp.MustCompile(`attempted methods \[([^\]]*)\]`)

// describeError turns a connection error into Vietnamese text for the
// person. The first line is a summary; later lines add detail.
func describeError(err error, t sshx.Target) string {
	var (
		changed *sshx.HostKeyChangedError
		authErr *sshx.AuthError
		keyErr  *sshx.KeyFileError
		dnsErr  *net.DNSError
		netErr  net.Error
	)
	lower := strings.ToLower(err.Error())
	switch {
	case errors.As(err, &changed):
		return fmt.Sprintf("CẢNH BÁO: host key của %s đã thay đổi, LawBridge từ chối kết nối.\n"+
			"  Server đang đưa ra: %s %s\n"+
			"  Key đã lưu tại:     %s\n"+
			"Có thể đang có tấn công man-in-the-middle, hoặc server vừa được cài lại.\n"+
			"Chỉ khi chắc chắn server đã đổi key, hãy xoá dòng tương ứng trong file trên rồi thử lại.",
			changed.Host, changed.KeyType, changed.Fingerprint, strings.Join(changed.KnownIn, ", "))
	case errors.Is(err, sshx.ErrHostKeyRejected):
		return "Đã huỷ: bạn chưa tin tưởng host key của server."
	case errors.Is(err, sshx.ErrCancelled):
		return "Đã huỷ đăng nhập."
	case errors.Is(err, context.Canceled):
		return "Đã huỷ kết nối."
	case errors.As(err, &keyErr):
		switch {
		case errors.Is(keyErr, sshx.ErrPuTTYKey):
			return fmt.Sprintf("Key %s là định dạng PuTTY (.ppk), LawBridge chưa đọc được.\n"+
				"Mở PuTTYgen → Load key → Conversions → Export OpenSSH key, rồi chọn file vừa xuất.", keyErr.Path)
		case errors.Is(keyErr, fs.ErrNotExist):
			return fmt.Sprintf("Không tìm thấy file key %s.", keyErr.Path)
		default:
			return fmt.Sprintf("Không dùng được key %s: %v", keyErr.Path, keyErr.Err)
		}
	case errors.As(err, &authErr):
		msg := fmt.Sprintf("Đăng nhập %s thất bại: server không chấp nhận key hoặc mật khẩu.", t)
		if m := attemptedMethods.FindStringSubmatch(authErr.Error()); m != nil {
			msg += "\nĐã thử: " + describeMethods(m[1])
		}
		return msg
	case errors.As(err, &dnsErr):
		return fmt.Sprintf("Không tìm thấy máy %s (lỗi phân giải tên).", t.Host)
	case strings.Contains(lower, "refused"):
		return fmt.Sprintf("Server %s từ chối kết nối ở cổng %d. sshd có đang chạy không?", t.Host, t.Port)
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return fmt.Sprintf("Hết thời gian chờ khi kết nối tới %s.", t)
	case strings.Contains(lower, "no common algorithm"):
		return fmt.Sprintf("Không thương lượng được thuật toán mã hoá với %s (server quá cũ?).\n%v", t, err)
	}
	return fmt.Sprintf("Lỗi kết nối tới %s: %v", t, err)
}

func describeMethods(list string) string {
	names := map[string]string{
		"publickey":            "key",
		"password":             "mật khẩu",
		"keyboard-interactive": "mật khẩu (keyboard-interactive)",
	}
	var out []string
	for f := range strings.FieldsSeq(list) {
		if f == "none" {
			continue
		}
		if n, ok := names[f]; ok {
			f = n
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		return "không có phương thức nào server chấp nhận"
	}
	return strings.Join(out, ", ")
}

// exitMessage describes how a shell ended.
func exitMessage(err error) string {
	var ee *ssh.ExitError
	switch {
	case err == nil:
		return "Phiên đã kết thúc"
	case errors.As(err, &ee):
		if sig := ee.Signal(); sig != "" {
			return "Phiên bị dừng bởi tín hiệu " + sig
		}
		return fmt.Sprintf("Phiên đã kết thúc (mã thoát %d)", ee.ExitStatus())
	case errors.Is(err, io.EOF):
		return "Mất kết nối tới server"
	}
	var missing *ssh.ExitMissingError
	if errors.As(err, &missing) {
		return "Mất kết nối tới server"
	}
	return "Phiên kết thúc: " + err.Error()
}
