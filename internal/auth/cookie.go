package auth

import (
	"net/http"
	"time"
)

// CookieConfig describes the httpOnly cookie that carries the access token for browser clients.
type CookieConfig struct {
	Name     string
	Domain   string
	Secure   bool
	SameSite http.SameSite
	// MaxAge of 0 makes it a session cookie.
	MaxAge time.Duration
}

const cookiePath = "/api"

func (c CookieConfig) Set(w http.ResponseWriter, token string) {
	cookie := c.base()
	cookie.Value = token
	if c.MaxAge > 0 {
		cookie.MaxAge = int(c.MaxAge.Seconds())
		cookie.Expires = time.Now().Add(c.MaxAge)
	}

	http.SetCookie(w, cookie)
}

func (c CookieConfig) Clear(w http.ResponseWriter) {
	cookie := c.base()
	cookie.MaxAge = -1
	cookie.Expires = time.Unix(0, 0)

	http.SetCookie(w, cookie)
}

func (c CookieConfig) base() *http.Cookie {
	return &http.Cookie{
		Name:     c.Name,
		Path:     cookiePath,
		Domain:   c.Domain,
		Secure:   c.Secure,
		HttpOnly: true,
		SameSite: c.SameSite,
	}
}
