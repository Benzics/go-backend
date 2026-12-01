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

func TestValidateOneOfAndOmitNil(t *testing.T) {
	type partialUpdate struct {
		Email    *string `json:"email" validate:"omitnil,email,max=255"`
		Password string  `json:"password" validate:"omitempty,min=6"`
		Role     *string `json:"role" validate:"omitnil,oneof=customer admin"`
	}

	t.Run("nil and empty optional fields pass", func(t *testing.T) {
		if err := Validate(&partialUpdate{}); err != nil {
			t.Fatalf("expected nil error, got %v", err)
		}
	})

	t.Run("empty password passes while invalid email and role fail", func(t *testing.T) {
		badEmail := "not-an-email"
		badRole := "superuser"
		err := Validate(&partialUpdate{Email: &badEmail, Password: "", Role: &badRole})

		var errs ValidationErrors
		if !errors.As(err, &errs) {
			t.Fatalf("expected ValidationErrors, got %v", err)
		}
		if _, hasPassword := errs["password"]; hasPassword {
			t.Fatalf("empty password should be ignored on partial update, got %v", errs)
		}
		want := ValidationErrors{
			"email": {"The email field must be a valid email address."},
			"role":  {"The selected role is invalid."},
		}
		if !reflect.DeepEqual(errs, want) {
			t.Fatalf("errors = %#v\nwant %#v", errs, want)
		}
	})
}
