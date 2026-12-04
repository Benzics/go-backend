package mail

import (
	"context"
	"fmt"
	"html"
	"math"
	"strings"
	"time"
)

// Message represents an outbound email payload.
type Message struct {
	To      []string
	Subject string
	HTML    string
	Text    string
}

// Sender delivers outbound email messages.
type Sender interface {
	Send(ctx context.Context, msg Message) error
}

// PasswordResetOTPMessage builds the vendor password reset OTP email.
func PasswordResetOTPMessage(to, recipientName, otp string, ttl time.Duration) Message {
	minutes := int(math.Ceil(ttl.Minutes()))
	if minutes <= 0 {
		minutes = 10
	}

	greeting := "Hello,"
	if name := strings.TrimSpace(recipientName); name != "" {
		greeting = fmt.Sprintf("Hello %s,", name)
	}

	safeGreeting := html.EscapeString(greeting)
	safeOTP := html.EscapeString(otp)

	htmlBody := fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head><meta charset="UTF-8"><title>Password Reset OTP</title></head>
<body style="font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif; color: #1f2937; line-height: 1.6; margin: 0; padding: 24px; background-color: #f9fafb;">
  <div style="max-width: 520px; margin: 0 auto; background: #ffffff; border-radius: 12px; padding: 32px; border: 1px solid #e5e7eb;">
    <h1 style="font-size: 20px; margin: 0 0 16px; color: #111827;">Password Reset OTP</h1>
    <p style="margin: 0 0 12px;">%s</p>
    <p style="margin: 0 0 20px;">You requested to reset your MunchDash password. Use the OTP code below to continue:</p>
    <div style="background: #f3f4f6; border-radius: 8px; padding: 16px; text-align: center; margin: 0 0 20px;">
      <span style="font-size: 32px; font-weight: 700; letter-spacing: 8px; color: #111827;">%s</span>
    </div>
    <p style="margin: 0 0 12px;">This code will expire in %d minutes.</p>
    <p style="margin: 0; color: #6b7280; font-size: 14px;">If you did not request a password reset, please ignore this email.</p>
  </div>
</body>
</html>`, safeGreeting, safeOTP, minutes)

	textBody := fmt.Sprintf(
		"%s\n\nYou requested to reset your MunchDash password.\n\nYour OTP code is: %s\n\nThis code will expire in %d minutes.\n\nIf you did not request a password reset, please ignore this email.",
		greeting, otp, minutes,
	)

	return Message{
		To:      []string{to},
		Subject: "Password Reset OTP",
		HTML:    htmlBody,
		Text:    textBody,
	}
}

// EmailVerificationOTPMessage builds the vendor email verification OTP email.
func EmailVerificationOTPMessage(to, recipientName, otp string, ttl time.Duration) Message {
	minutes := int(math.Ceil(ttl.Minutes()))
	if minutes <= 0 {
		minutes = 10
	}

	greeting := "Hello,"
	if name := strings.TrimSpace(recipientName); name != "" {
		greeting = fmt.Sprintf("Hello %s,", name)
	}

	safeGreeting := html.EscapeString(greeting)
	safeOTP := html.EscapeString(otp)

	htmlBody := fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head><meta charset="UTF-8"><title>Verify Your Email</title></head>
<body style="font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif; color: #1f2937; line-height: 1.6; margin: 0; padding: 24px; background-color: #f9fafb;">
  <div style="max-width: 520px; margin: 0 auto; background: #ffffff; border-radius: 12px; padding: 32px; border: 1px solid #e5e7eb;">
    <h1 style="font-size: 20px; margin: 0 0 16px; color: #111827;">Verify Your Email</h1>
    <p style="margin: 0 0 12px;">%s</p>
    <p style="margin: 0 0 20px;">Use the 4-digit verification code below to confirm your MunchDash vendor email address:</p>
    <div style="background: #f3f4f6; border-radius: 8px; padding: 16px; text-align: center; margin: 0 0 20px;">
      <span style="font-size: 32px; font-weight: 700; letter-spacing: 8px; color: #1A8435;">%s</span>
    </div>
    <p style="margin: 0 0 12px;">This code will expire in %d minutes.</p>
    <p style="margin: 0; color: #6b7280; font-size: 14px;">If you did not request this verification code, please ignore this email.</p>
  </div>
</body>
</html>`, safeGreeting, safeOTP, minutes)

	textBody := fmt.Sprintf(
		"%s\n\nUse the 4-digit verification code below to confirm your MunchDash vendor email address:\n\nYour verification code is: %s\n\nThis code will expire in %d minutes.\n\nIf you did not request this verification code, please ignore this email.",
		greeting, otp, minutes,
	)

	return Message{
		To:      []string{to},
		Subject: "Verify Your MunchDash Email",
		HTML:    htmlBody,
		Text:    textBody,
	}
}
