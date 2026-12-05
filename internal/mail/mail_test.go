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

func TestKYBApprovedMessage(t *testing.T) {
	msg := KYBApprovedMessage("owner@kitchen.com", "Chef <Ada>", "Ada's & Sons Kitchen")

	if len(msg.To) != 1 || msg.To[0] != "owner@kitchen.com" {
		t.Fatalf("To = %v, want [owner@kitchen.com]", msg.To)
	}
	if msg.Subject != "Your MunchDash Business Verification Is Approved" {
		t.Fatalf("Subject = %q", msg.Subject)
	}
	if !strings.Contains(msg.Text, "Hello Chef <Ada>,") {
		t.Fatalf("Text missing greeting: %q", msg.Text)
	}
	if !strings.Contains(msg.Text, "Ada's & Sons Kitchen") {
		t.Fatalf("Text missing kitchen name: %q", msg.Text)
	}
	if !strings.Contains(msg.HTML, "Chef &lt;Ada&gt;") {
		t.Fatalf("HTML did not escape recipient name: %q", msg.HTML)
	}
	if !strings.Contains(msg.HTML, "Ada&#39;s &amp; Sons Kitchen") {
		t.Fatalf("HTML did not escape kitchen name: %q", msg.HTML)
	}
}

func TestKYBDisapprovedMessage(t *testing.T) {
	t.Run("includes escaped rejection reason when provided", func(t *testing.T) {
		msg := KYBDisapprovedMessage("owner@kitchen.com", "Ada", "Mama Put", "CAC cert <blurry> & unreadable")

		if len(msg.To) != 1 || msg.To[0] != "owner@kitchen.com" {
			t.Fatalf("To = %v, want [owner@kitchen.com]", msg.To)
		}
		if msg.Subject != "Action Required: Your MunchDash Business Verification Was Disapproved" {
			t.Fatalf("Subject = %q", msg.Subject)
		}
		if !strings.Contains(msg.Text, "Reason for Disapproval:\nCAC cert <blurry> & unreadable") {
			t.Fatalf("Text missing rejection reason: %q", msg.Text)
		}
		if !strings.Contains(msg.HTML, "CAC cert &lt;blurry&gt; &amp; unreadable") {
			t.Fatalf("HTML did not escape rejection reason: %q", msg.HTML)
		}
	})

	t.Run("omits rejection reason block when blank", func(t *testing.T) {
		msg := KYBDisapprovedMessage("owner@kitchen.com", "", "", "   ")

		if !strings.Contains(msg.Text, "Hello,\n") {
			t.Fatalf("Text missing default greeting: %q", msg.Text)
		}
		if !strings.Contains(msg.Text, "for your kitchen") {
			t.Fatalf("Text missing default business label: %q", msg.Text)
		}
		if strings.Contains(msg.Text, "Reason for Disapproval") || strings.Contains(msg.HTML, "Reason for Disapproval") {
			t.Fatalf("expected reason section to be omitted when blank")
		}
	})
}
