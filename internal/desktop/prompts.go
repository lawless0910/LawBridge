package desktop

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/lawless0910/LawBridge/internal/sshx"
	"golang.org/x/crypto/ssh"
)

// Prompt kinds.
const (
	PromptHostKey   = "hostkey"
	PromptSecret    = "secret"
	PromptChallenge = "challenge"
)

// PromptRequest asks the UI to show a dialog. Answer with AnswerPrompt.
type PromptRequest struct {
	ID          string        `json:"id"`
	TabID       string        `json:"tab_id"`
	Kind        string        `json:"kind"`
	Title       string        `json:"title"`
	Message     string        `json:"message"`
	Note        string        `json:"note,omitempty"`
	Error       string        `json:"error,omitempty"` // e.g. "wrong password, try again"
	Host        string        `json:"host,omitempty"`
	KeyType     string        `json:"key_type,omitempty"`
	Fingerprint string        `json:"fingerprint,omitempty"`
	Fields      []PromptField `json:"fields,omitempty"`
	Confirm     string        `json:"confirm"`
}

// PromptField is one input in a prompt.
type PromptField struct {
	Label  string `json:"label"`
	Secret bool   `json:"secret"`
}

type answer struct {
	ok     bool
	values []string
}

type pending struct {
	tabID string
	ch    chan answer
	ctx   context.CancelFunc
}

type prompts struct {
	emit    func(name string, args ...any)
	mu      sync.Mutex
	pending map[string]*pending
}

// ask shows a prompt and waits for the answer or ctx.
func (p *prompts) ask(ctx context.Context, req PromptRequest) (answer, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req.ID = newID()
	pd := &pending{tabID: req.TabID, ch: make(chan answer, 1), ctx: cancel}
	p.mu.Lock()
	p.pending[req.ID] = pd
	p.mu.Unlock()
	p.emit(EventPrompt, req)
	select {
	case a := <-pd.ch:
		return a, nil
	case <-ctx.Done():
		p.mu.Lock()
		delete(p.pending, req.ID)
		p.mu.Unlock()
		p.emit(EventPromptDone, req.ID)
		return answer{}, ctx.Err()
	}
}

func (p *prompts) answer(id string, ok bool, values []string) error {
	p.mu.Lock()
	pd := p.pending[id]
	delete(p.pending, id)
	p.mu.Unlock()
	if pd == nil {
		return errors.New("hộp thoại này đã hết hạn")
	}
	pd.ch <- answer{ok: ok, values: values}
	return nil
}

// cancelTab withdraws every prompt that belongs to a tab.
func (p *prompts) cancelTab(tabID string) {
	p.mu.Lock()
	var cancels []context.CancelFunc
	for _, pd := range p.pending {
		if pd.tabID == tabID {
			cancels = append(cancels, pd.ctx)
		}
	}
	p.mu.Unlock()
	for _, c := range cancels {
		c()
	}
}

// tabPrompter adapts prompts to sshx.Prompter for one tab, with the
// Vietnamese wording the person sees.
type tabPrompter struct {
	p     *prompts
	tabID string
}

func (tp *tabPrompter) ConfirmHostKey(ctx context.Context, req sshx.HostKeyRequest) (bool, error) {
	short := strings.TrimPrefix(req.Key.Type(), "ssh-")
	if strings.HasPrefix(short, "ecdsa") {
		short = "ecdsa"
	}
	a, err := tp.p.ask(ctx, PromptRequest{
		TabID:   tp.tabID,
		Kind:    PromptHostKey,
		Title:   "Server lần đầu kết nối",
		Message: fmt.Sprintf("LawBridge chưa từng kết nối tới %s nên chưa biết host key của server này.", req.Host),
		Note: fmt.Sprintf("Hãy so fingerprint bên dưới với fingerprint thật của server "+
			"(chạy trên server: ssh-keygen -lf /etc/ssh/ssh_host_%s_key.pub) trước khi tin tưởng. "+
			"Key sẽ được lưu lại; nếu sau này server đưa ra key khác, LawBridge sẽ chặn kết nối.", short),
		Host:        req.Host,
		KeyType:     req.Key.Type(),
		Fingerprint: ssh.FingerprintSHA256(req.Key),
		Confirm:     "Tin tưởng và kết nối",
	})
	if err != nil {
		return false, err
	}
	return a.ok, nil
}

func (tp *tabPrompter) Secret(ctx context.Context, req sshx.SecretRequest) (string, bool, error) {
	pr := PromptRequest{TabID: tp.tabID, Kind: PromptSecret}
	switch req.Kind {
	case sshx.SecretPassphrase:
		pr.Title = "Mở khoá SSH key"
		pr.Message = "Nhập passphrase của key " + req.KeyFile
		pr.Fields = []PromptField{{Label: "Passphrase", Secret: true}}
		pr.Confirm = "Mở khoá"
		if req.Attempt > 1 {
			pr.Error = "Passphrase không đúng, hãy thử lại."
		}
	default:
		pr.Title = "Đăng nhập"
		pr.Message = "Mật khẩu cho " + req.Target.String()
		pr.Note = "Mật khẩu chỉ dùng cho lần đăng nhập này, LawBridge không lưu lại."
		pr.Fields = []PromptField{{Label: "Mật khẩu", Secret: true}}
		pr.Confirm = "Đăng nhập"
		if req.Attempt > 1 {
			pr.Error = "Mật khẩu không đúng, hãy thử lại."
		}
	}
	a, err := tp.p.ask(ctx, pr)
	if err != nil {
		return "", false, err
	}
	if !a.ok || len(a.values) != 1 {
		return "", false, nil
	}
	return a.values[0], true, nil
}

func (tp *tabPrompter) Challenge(ctx context.Context, req sshx.ChallengeRequest) ([]string, bool, error) {
	pr := PromptRequest{
		TabID:   tp.tabID,
		Kind:    PromptChallenge,
		Title:   "Đăng nhập",
		Message: strings.TrimSpace(req.Instruction),
		Note:    "Câu trả lời chỉ dùng cho lần đăng nhập này, LawBridge không lưu lại.",
		Confirm: "Gửi",
	}
	if n := strings.TrimSpace(req.Name); n != "" {
		pr.Title = n
	}
	if pr.Message == "" {
		pr.Message = "Server " + req.Target.String() + " yêu cầu xác thực."
	}
	if req.Attempt > 1 {
		pr.Error = "Server từ chối câu trả lời, hãy thử lại."
	}
	for i, q := range req.Questions {
		secret := true
		if i < len(req.Echo) {
			secret = !req.Echo[i]
		}
		pr.Fields = append(pr.Fields, PromptField{Label: strings.TrimSpace(q), Secret: secret})
	}
	a, err := tp.p.ask(ctx, pr)
	if err != nil {
		return nil, false, err
	}
	if !a.ok || len(a.values) != len(req.Questions) {
		return nil, false, nil
	}
	return a.values, true, nil
}
