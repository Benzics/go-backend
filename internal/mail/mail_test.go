package mail

import (
	"strings"
	"testing"
	"time"
)

func TestEmailVerificationOTPMessage(t *testing.T) {
	msg := EmailVerificationOTPMessage("chef@example.com", "Chef <Ada>", "4829", 10*time.Minute)

	if len(msg.To) != 1 || msg.To[0] != "chef@example.com" {
		t.Fatalf("To = %v, want [chef@example.com]", msg.To)
	}
	if msg.Subject != "Verify Your MunchDash Email" {
		t.Fatalf("Subject = %q, want %q", msg.Subject, "Verify Your MunchDash Email")
	}
	if !strings.Contains(msg.Text, "Your verification code is: 4829") {
		t.Fatalf("Text missing OTP: %q", msg.Text)
	}
	if !strings.Contains(msg.Text, "10 minutes") {
		t.Fatalf("Text missing TTL: %q", msg.Text)
	}
	if !strings.Contains(msg.HTML, "Chef &lt;Ada&gt;") {
		t.Fatalf("HTML did not escape recipient name: %q", msg.HTML)
	}
	if !strings.Contains(msg.HTML, "4829") {
		t.Fatalf("HTML missing OTP: %q", msg.HTML)
	}
}
