package mail

import (
	"context"
	"errors"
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

func validateMessage(msg Message) error {
	if len(msg.To) == 0 {
		return errors.New("send email: at least one recipient is required")
	}
	if strings.TrimSpace(msg.Subject) == "" {
		return errors.New("send email: subject is required")
	}
	if strings.TrimSpace(msg.HTML) == "" && strings.TrimSpace(msg.Text) == "" {
		return errors.New("send email: html or text body is required")
	}
	return nil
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

// KYBApprovedMessage builds the email sent to a kitchen when its KYB documents are approved.
func KYBApprovedMessage(to, recipientName, kitchenName string) Message {
	greeting := "Hello,"
	if name := strings.TrimSpace(recipientName); name != "" {
		greeting = fmt.Sprintf("Hello %s,", name)
	}

	businessLabel := "your kitchen"
	if kName := strings.TrimSpace(kitchenName); kName != "" {
		businessLabel = kName
	}

	safeGreeting := html.EscapeString(greeting)
	safeBusiness := html.EscapeString(businessLabel)

	htmlBody := fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head><meta charset="UTF-8"><title>Business Verification Approved</title></head>
<body style="font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif; color: #1f2937; line-height: 1.6; margin: 0; padding: 24px; background-color: #f9fafb;">
  <div style="max-width: 520px; margin: 0 auto; background: #ffffff; border-radius: 12px; padding: 32px; border: 1px solid #e5e7eb;">
    <h1 style="font-size: 20px; margin: 0 0 16px; color: #111827;">Business Verification Approved</h1>
    <p style="margin: 0 0 12px;">%s</p>
    <p style="margin: 0 0 16px;">Great news! Your CAC business verification (KYB) documents for <strong>%s</strong> have been approved.</p>
    <div style="background: #ecfdf5; border: 1px solid #a7f3d0; border-radius: 8px; padding: 14px 16px; margin: 0 0 20px; color: #065f46; font-size: 14px;">
      Your business is now verified on MunchDash. The unregistered sales limit has been lifted for your kitchen.
    </div>
    <p style="margin: 0; color: #6b7280; font-size: 14px;">Thank you for partnering with MunchDash.</p>
  </div>
</body>
</html>`, safeGreeting, safeBusiness)

	textBody := fmt.Sprintf(
		"%s\n\nGreat news! Your CAC business verification (KYB) documents for %s have been approved.\n\nYour business is now verified on MunchDash. The unregistered sales limit has been lifted for your kitchen.\n\nThank you for partnering with MunchDash.",
		greeting, businessLabel,
	)

	return Message{
		To:      []string{to},
		Subject: "Your MunchDash Business Verification Is Approved",
		HTML:    htmlBody,
		Text:    textBody,
	}
}

// KYBDisapprovedMessage builds the email sent to a kitchen when its KYB documents are disapproved.
func KYBDisapprovedMessage(to, recipientName, kitchenName, rejectionReason string) Message {
	greeting := "Hello,"
	if name := strings.TrimSpace(recipientName); name != "" {
		greeting = fmt.Sprintf("Hello %s,", name)
	}

	businessLabel := "your kitchen"
	if kName := strings.TrimSpace(kitchenName); kName != "" {
		businessLabel = kName
	}

	trimmedReason := strings.TrimSpace(rejectionReason)
	safeGreeting := html.EscapeString(greeting)
	safeBusiness := html.EscapeString(businessLabel)

	reasonHTML := ""
	reasonText := ""
	if trimmedReason != "" {
		reasonHTML = fmt.Sprintf(`
    <div style="background: #fef2f2; border: 1px solid #fecaca; border-radius: 8px; padding: 14px 16px; margin: 0 0 20px;">
      <p style="margin: 0 0 6px; font-weight: 600; color: #991b1b; font-size: 14px;">Reason for Disapproval</p>
      <p style="margin: 0; color: #7f1d1d; font-size: 14px; white-space: pre-line;">%s</p>
    </div>`, html.EscapeString(trimmedReason))
		reasonText = fmt.Sprintf("\n\nReason for Disapproval:\n%s", trimmedReason)
	}

	htmlBody := fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head><meta charset="UTF-8"><title>Business Verification Disapproved</title></head>
<body style="font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif; color: #1f2937; line-height: 1.6; margin: 0; padding: 24px; background-color: #f9fafb;">
  <div style="max-width: 520px; margin: 0 auto; background: #ffffff; border-radius: 12px; padding: 32px; border: 1px solid #e5e7eb;">
    <h1 style="font-size: 20px; margin: 0 0 16px; color: #111827;">Business Verification Disapproved</h1>
    <p style="margin: 0 0 12px;">%s</p>
    <p style="margin: 0 0 16px;">We reviewed the CAC business verification (KYB) documents submitted for <strong>%s</strong>, and we were unable to approve them at this time.</p>%s
    <p style="margin: 0 0 12px;">Please open the MunchDash Vendors app, go to <strong>Verify Business</strong>, and resubmit your updated CAC details and document.</p>
    <p style="margin: 0; color: #6b7280; font-size: 14px;">Your kitchen remains on the unregistered sales threshold until your business verification is approved.</p>
  </div>
</body>
</html>`, safeGreeting, safeBusiness, reasonHTML)

	textBody := fmt.Sprintf(
		"%s\n\nWe reviewed the CAC business verification (KYB) documents submitted for %s, and we were unable to approve them at this time.%s\n\nPlease open the MunchDash Vendors app, go to Verify Business, and resubmit your updated CAC details and document.\n\nYour kitchen remains on the unregistered sales threshold until your business verification is approved.",
		greeting, businessLabel, reasonText,
	)

	return Message{
		To:      []string{to},
		Subject: "Action Required: Your MunchDash Business Verification Was Disapproved",
		HTML:    htmlBody,
		Text:    textBody,
	}
}
