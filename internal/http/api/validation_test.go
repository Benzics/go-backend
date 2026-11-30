package api

import (
	"errors"
	"reflect"
	"testing"
)

type sampleRequest struct {
	Name                 string `json:"name" validate:"required,max=5"`
	Email                string `json:"email" validate:"required,email"`
	Password             string `json:"password" validate:"required,min=6"`
	PasswordConfirmation string `json:"password_confirmation" validate:"eqfield=Password"`
}

func TestValidateMapsToLaravelMessages(t *testing.T) {
	err := Validate(&sampleRequest{
		Name:                 "too long name",
		Email:                "not-an-email",
		Password:             "abc",
		PasswordConfirmation: "xyz",
	})

	var errs ValidationErrors
	if !errors.As(err, &errs) {
		t.Fatalf("expected ValidationErrors, got %T: %v", err, err)
	}

	want := ValidationErrors{
		"name":  {"The name field must not be greater than 5 characters."},
		"email": {"The email field must be a valid email address."},
		"password": {
			"The password field must be at least 6 characters.",
			"The password field confirmation does not match.",
		},
	}
	if !reflect.DeepEqual(errs, want) {
		t.Fatalf("errors = %#v\nwant %#v", errs, want)
	}
}

func TestValidateRequired(t *testing.T) {
	err := Validate(&sampleRequest{})

	var errs ValidationErrors
	if !errors.As(err, &errs) {
		t.Fatalf("expected ValidationErrors, got %v", err)
	}
	if got := errs["email"]; len(got) != 1 || got[0] != "The email field is required." {
		t.Fatalf("email errors = %v", got)
	}
}

func TestValidatePasses(t *testing.T) {
	err := Validate(&sampleRequest{Name: "Ada", Email: "ada@munchdash.com", Password: "secret", PasswordConfirmation: "secret"})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
}

func TestValidationErrorsResponseMessage(t *testing.T) {
	tests := []struct {
		name string
		errs ValidationErrors
		want string
	}{
		{"single", ValidationErrors{"email": {"A"}}, "A"},
		{"two", ValidationErrors{"email": {"A"}, "name": {"B"}}, "A (and 1 more error)"},
		{"three", ValidationErrors{"email": {"A", "B"}, "name": {"C"}}, "A (and 2 more errors)"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.errs.Response()["message"]; got != tt.want {
				t.Fatalf("message = %q, want %q", got, tt.want)
			}
		})
	}
}
