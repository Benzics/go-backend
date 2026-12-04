package config

import "testing"

func TestFormattedMailFrom(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
		want string
	}{
		{
			name: "formats bare address with display name",
			cfg:  Config{MailFrom: "info@munchdashng.com", MailFromName: "MunchDash"},
			want: "MunchDash <info@munchdashng.com>",
		},
		{
			name: "keeps already formatted address unchanged",
			cfg:  Config{MailFrom: "Support <support@munchdashng.com>", MailFromName: "MunchDash"},
			want: "Support <support@munchdashng.com>",
		},
		{
			name: "uses bare address when display name is empty",
			cfg:  Config{MailFrom: "info@munchdashng.com", MailFromName: ""},
			want: "info@munchdashng.com",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cfg.FormattedMailFrom(); got != tt.want {
				t.Fatalf("FormattedMailFrom() = %q, want %q", got, tt.want)
			}
		})
	}
}
