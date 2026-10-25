package auth

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/shamir0xe/0xespace-core/internal/config"
	"github.com/shamir0xe/0xespace-core/internal/mail"
	"github.com/shamir0xe/0xespace-core/internal/testutil"
	"github.com/shamir0xe/0xespace-core/internal/user"
)

// captureMailer records sent messages; set fail to simulate an SMTP outage.
type captureMailer struct {
	mu   sync.Mutex
	sent []mail.Message
	fail bool
}

func (m *captureMailer) Send(_ context.Context, msg mail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return errors.New("smtp down")
	}
	m.sent = append(m.sent, msg)
	return nil
}

var codeRe = regexp.MustCompile(`>\s*(\d{6})\s*</div>`)

func (m *captureMailer) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sent)
}

// lastCode extracts the code from the most recent email.
func (m *captureMailer) lastCode(t *testing.T) string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sent) == 0 {
		t.Fatal("no email was sent")
	}
	match := codeRe.FindStringSubmatch(m.sent[len(m.sent)-1].HTML)
	if match == nil {
		t.Fatal("no code found in email")
	}
	return match[1]
}

type fixture struct {
	svc    *Service
	db     *gorm.DB
	mailer *captureMailer
	clock  *time.Time
}

func (f *fixture) advance(d time.Duration) { *f.clock = f.clock.Add(d) }

func testConfig() config.Auth {
	return config.Auth{
		TokenIdleTTL:       3 * time.Hour,
		TokenMaxTTL:        720 * time.Hour,
		TokenTouchInterval: time.Minute,
		CodeTTL:            15 * time.Minute,
		CodeMaxAttempts:    5,
		CodeResendCooldown: time.Minute,
		CodeMaxPerHour:     5,
		BcryptCost:         4, // fast tests; production uses >= 10
	}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := testutil.DB(t)
	m := &captureMailer{}
	svc, err := NewService(db, m, testConfig(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Now().UTC().Truncate(time.Microsecond)
	svc.now = func() time.Time { return clock }
	return &fixture{svc: svc, db: db, mailer: m, clock: &clock}
}

func (f *fixture) register(t *testing.T, username, email string) *user.User {
	t.Helper()
	u, sent, err := f.svc.Register(context.Background(), RegisterInput{
		Username: username, Email: email, Password: "s3cret-pass", Name: " Jane ",
	})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if !sent {
		t.Fatal("verification email should have been sent")
	}
	return u
}

// verified registers a user and confirms their email.
func (f *fixture) verified(t *testing.T, username, email string) *user.User {
	t.Helper()
	u := f.register(t, username, email)
	if _, err := f.svc.VerifyEmail(context.Background(), username, f.mailer.lastCode(t)); err != nil {
		t.Fatalf("verify: %v", err)
	}
	return u
}

func TestRegisterVerifyLogin(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	u := f.register(t, "jane.doe1", "Jane@Example.com")
	if u.Email != "jane@example.com" || u.Name == nil || *u.Name != "Jane" || u.IsEmailConfirmed || u.IsAdmin {
		t.Fatalf("unexpected user: %+v", u)
	}

	if _, err := f.svc.Login(ctx, "jane.doe1", "s3cret-pass"); !errors.Is(err, ErrEmailNotVerified) {
		t.Fatalf("login before verification: got %v", err)
	}
	if _, err := f.svc.VerifyEmail(ctx, "jane.doe1", "000000"); !errors.Is(err, ErrCodeInvalid) {
		t.Fatalf("wrong code: got %v", err)
	}

	s, err := f.svc.VerifyEmail(ctx, "JANE@example.com", f.mailer.lastCode(t))
	if err != nil {
		t.Fatalf("verify by email: %v", err)
	}
	if s.Token == "" || !s.User.IsEmailConfirmed {
		t.Fatalf("unexpected session: %+v", s)
	}
	if _, err := f.svc.VerifyEmail(ctx, "jane.doe1", "123456"); !errors.Is(err, ErrAlreadyVerified) {
		t.Fatalf("second verification: got %v", err)
	}

	for _, login := range []string{"jane.doe1", "jane@example.com", "JANE@EXAMPLE.COM"} {
		if _, err := f.svc.Login(ctx, login, "s3cret-pass"); err != nil {
			t.Fatalf("login with %q: %v", login, err)
		}
	}
	if _, err := f.svc.Login(ctx, "jane.doe1", "wrong-pass"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password: got %v", err)
	}
	if _, err := f.svc.Login(ctx, "nobody123", "s3cret-pass"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("unknown user: got %v", err)
	}
}

func TestRegisterRejectsDuplicatesAndInvalidInput(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.register(t, "jane.doe1", "jane@example.com")

	cases := []struct {
		in   RegisterInput
		want error
	}{
		{RegisterInput{Username: "jane.doe1", Email: "other@example.com", Password: "s3cret-pass"}, ErrUsernameTaken},
		{RegisterInput{Username: "other.user", Email: "JANE@example.com", Password: "s3cret-pass"}, ErrEmailTaken},
	}
	for _, c := range cases {
		if _, _, err := f.svc.Register(ctx, c.in); !errors.Is(err, c.want) {
			t.Errorf("Register(%+v): got %v, want %v", c.in, err, c.want)
		}
	}

	var ve *ValidationError
	for _, in := range []RegisterInput{
		{Username: "short", Email: "a@example.com", Password: "s3cret-pass"},
		{Username: "valid.user", Email: "nope", Password: "s3cret-pass"},
		{Username: "valid.user", Email: "a@example.com", Password: "short"},
	} {
		if _, _, err := f.svc.Register(ctx, in); !errors.As(err, &ve) {
			t.Errorf("Register(%+v): got %v, want a ValidationError", in, err)
		}
	}
}

func TestRegisterWhenMailFails(t *testing.T) {
	f := newFixture(t)
	f.mailer.fail = true
	u, sent, err := f.svc.Register(context.Background(), RegisterInput{
		Username: "jane.doe1", Email: "jane@example.com", Password: "s3cret-pass",
	})
	if err != nil || sent || u == nil {
		t.Fatalf("user must still be created when mail fails: user=%v sent=%v err=%v", u, sent, err)
	}
}

func TestCodeAttemptsAreLimited(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.register(t, "jane.doe1", "jane@example.com")
	code := f.mailer.lastCode(t)

	for i := range 5 {
		if _, err := f.svc.VerifyEmail(ctx, "jane.doe1", "999999"); !errors.Is(err, ErrCodeInvalid) {
			t.Fatalf("attempt %d: got %v", i+1, err)
		}
	}
	if _, err := f.svc.VerifyEmail(ctx, "jane.doe1", code); !errors.Is(err, ErrCodeAttemptsExceeded) {
		t.Fatalf("the right code after 5 failures must be refused: got %v", err)
	}

	// A new code after the cooldown works again.
	f.advance(time.Minute + time.Second)
	if err := f.svc.ResendVerification(ctx, "jane@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.VerifyEmail(ctx, "jane.doe1", f.mailer.lastCode(t)); err != nil {
		t.Fatalf("new code: %v", err)
	}
}

func TestCodeExpires(t *testing.T) {
	f := newFixture(t)
	f.register(t, "jane.doe1", "jane@example.com")
	f.advance(15 * time.Minute)
	if _, err := f.svc.VerifyEmail(context.Background(), "jane.doe1", f.mailer.lastCode(t)); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("got %v, want ErrCodeExpired", err)
	}
}

func TestResendCooldownHourlyCapAndLatestCodeOnly(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.register(t, "jane.doe1", "jane@example.com") // code #1
	first := f.mailer.lastCode(t)

	if err := f.svc.ResendVerification(ctx, "jane@example.com"); err != nil {
		t.Fatal(err)
	}
	if f.mailer.count() != 1 {
		t.Fatal("resend within the cooldown must not send an email")
	}

	for i := 2; i <= 5; i++ { // codes #2..#5
		f.advance(61 * time.Second)
		if err := f.svc.ResendVerification(ctx, "jane@example.com"); err != nil {
			t.Fatal(err)
		}
		if f.mailer.count() != i {
			t.Fatalf("resend %d should have sent an email", i)
		}
	}
	f.advance(61 * time.Second)
	if err := f.svc.ResendVerification(ctx, "jane@example.com"); err != nil {
		t.Fatal(err)
	}
	if f.mailer.count() != 5 {
		t.Fatal("the 6th code within an hour must not be sent")
	}

	latest := f.mailer.lastCode(t)
	if first != latest {
		if _, err := f.svc.VerifyEmail(ctx, "jane.doe1", first); !errors.Is(err, ErrCodeInvalid) {
			t.Fatalf("an older code must be invalid: got %v", err)
		}
	}
	if _, err := f.svc.VerifyEmail(ctx, "jane.doe1", latest); err != nil {
		t.Fatalf("latest code: %v", err)
	}
}

func TestResendAndForgotDoNotRevealUnknownEmails(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if err := f.svc.ResendVerification(ctx, "ghost@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.ForgotPassword(ctx, "ghost@example.com"); err != nil {
		t.Fatal(err)
	}
	if f.mailer.count() != 0 {
		t.Fatal("no email may be sent for unknown addresses")
	}
}

func TestTokenLifetimeTouchAndLogout(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.verified(t, "jane.doe1", "jane@example.com")

	phone, err := f.svc.Login(ctx, "jane.doe1", "s3cret-pass")
	if err != nil {
		t.Fatal(err)
	}
	laptop, err := f.svc.Login(ctx, "jane.doe1", "s3cret-pass")
	if err != nil {
		t.Fatal(err)
	}

	var stored Token
	f.db.First(&stored, "id = ?", hashToken(phone.Token))
	if stored.ID == "" || stored.ID == phone.Token {
		t.Fatal("tokens must be stored hashed")
	}

	// Used every 2h: stays alive past the 3h idle timeout.
	for range 3 {
		f.advance(2 * time.Hour)
		if _, _, err := f.svc.Authenticate(ctx, phone.Token); err != nil {
			t.Fatalf("active token must stay valid: %v", err)
		}
	}
	// The laptop token was idle for 6h.
	if _, _, err := f.svc.Authenticate(ctx, laptop.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("idle token: got %v", err)
	}

	u, tok, err := f.svc.Authenticate(ctx, phone.Token)
	if err != nil || u.Username != "jane.doe1" {
		t.Fatalf("authenticate: %v", err)
	}
	if err := f.svc.Logout(ctx, tok.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Authenticate(ctx, phone.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("logged-out token: got %v", err)
	}
	if _, _, err := f.svc.Authenticate(ctx, "garbage"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("unknown token: got %v", err)
	}
}

func TestTokenMaxLifetime(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.verified(t, "jane.doe1", "jane@example.com")
	s, err := f.svc.Login(ctx, "jane.doe1", "s3cret-pass")
	if err != nil {
		t.Fatal(err)
	}
	for elapsed := time.Duration(0); elapsed < 720*time.Hour; elapsed += 2 * time.Hour {
		f.advance(2 * time.Hour)
		if _, _, err := f.svc.Authenticate(ctx, s.Token); err != nil {
			if elapsed+2*time.Hour > 720*time.Hour {
				return
			}
			t.Fatalf("token died early after %v: %v", elapsed+2*time.Hour, err)
		}
	}
	f.advance(2 * time.Hour)
	if _, _, err := f.svc.Authenticate(ctx, s.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("token older than the max lifetime: got %v", err)
	}
}

func TestPasswordReset(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.verified(t, "jane.doe1", "jane@example.com")
	old, err := f.svc.Login(ctx, "jane.doe1", "s3cret-pass")
	if err != nil {
		t.Fatal(err)
	}

	if err := f.svc.ForgotPassword(ctx, "JANE@example.com"); err != nil {
		t.Fatal(err)
	}
	code := f.mailer.lastCode(t)

	if err := f.svc.ResetPassword(ctx, "jane@example.com", code, "short"); err == nil {
		t.Fatal("weak password must be rejected")
	}
	if err := f.svc.ResetPassword(ctx, "jane@example.com", code, "brand-new-pass"); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if _, _, err := f.svc.Authenticate(ctx, old.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("reset must log out every device")
	}
	if _, err := f.svc.Login(ctx, "jane.doe1", "s3cret-pass"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal("old password must stop working")
	}
	if _, err := f.svc.Login(ctx, "jane.doe1", "brand-new-pass"); err != nil {
		t.Fatalf("new password: %v", err)
	}
	if err := f.svc.ResetPassword(ctx, "jane@example.com", code, "another-pass1"); !errors.Is(err, ErrCodeInvalid) {
		t.Fatalf("a code works only once: got %v", err)
	}
}

func TestVerificationCodeCannotResetPassword(t *testing.T) {
	f := newFixture(t)
	f.register(t, "jane.doe1", "jane@example.com")
	err := f.svc.ResetPassword(context.Background(), "jane@example.com", f.mailer.lastCode(t), "brand-new-pass")
	if !errors.Is(err, ErrCodeInvalid) {
		t.Fatalf("got %v, want ErrCodeInvalid", err)
	}
}

// A user row exactly as the Python backend wrote it must be able to log in.
func TestLegacyUserCanLogIn(t *testing.T) {
	f := newFixture(t)
	err := f.db.Exec(`INSERT INTO users (id, username, password, email, is_admin, is_email_confirmed, created_at, updated_at)
		VALUES ('01JHLEGACY0000000000000000', 'legacy.user', ?, 'Legacy@Example.com', true, true, now(), now())`,
		[]byte(pythonBcryptHash)).Error
	if err != nil {
		t.Fatal(err)
	}
	s, err := f.svc.Login(context.Background(), "legacy@example.com", "correct horse battery")
	if err != nil {
		t.Fatalf("legacy login: %v", err)
	}
	if !s.User.IsAdmin || s.User.ID != "01JHLEGACY0000000000000000" {
		t.Fatalf("unexpected user: %+v", s.User)
	}
}
