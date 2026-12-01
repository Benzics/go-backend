package api

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/go-playground/validator/v10"
)

// ValidationErrors maps a request field to its error messages, mirroring Laravel's 422 payload.
type ValidationErrors map[string][]string

func (v ValidationErrors) Error() string {
	return v.message()
}

func (v ValidationErrors) Add(field, message string) {
	v[field] = append(v[field], message)
}

// Response builds the Laravel-style body: {"message": "...", "errors": {"field": ["..."]}}.
func (v ValidationErrors) Response() map[string]any {
	return map[string]any{
		"message": v.message(),
		"errors":  map[string][]string(v),
	}
}

// message follows Laravel's format: the first error, plus "(and N more errors)".
func (v ValidationErrors) message() string {
	var first string
	total := 0

	for _, field := range slices.Sorted(maps.Keys(v)) {
		for _, msg := range v[field] {
			if total == 0 {
				first = msg
			}
			total++
		}
	}

	switch {
	case total == 0:
		return "The given data was invalid."
	case total == 1:
		return first
	case total == 2:
		return first + " (and 1 more error)"
	default:
		return fmt.Sprintf("%s (and %d more errors)", first, total-1)
	}
}

var validate = newValidator()

func newValidator() *validator.Validate {
	v := validator.New(validator.WithRequiredStructEnabled())

	v.RegisterTagNameFunc(func(field reflect.StructField) string {
		name := strings.SplitN(field.Tag.Get("json"), ",", 2)[0]
		if name == "-" {
			return ""
		}
		if name == "" {
			return field.Name
		}
		return name
	})

	return v
}

// Validate runs struct tag validation and returns ValidationErrors on failure.
func Validate(input any) error {
	err := validate.Struct(input)
	if err == nil {
		return nil
	}

	var fieldErrs validator.ValidationErrors
	if !errors.As(err, &fieldErrs) {
		return err
	}

	errs := ValidationErrors{}
	for _, fe := range fieldErrs {
		field, message := translate(fe)
		errs.Add(field, message)
	}

	return errs
}

func translate(fe validator.FieldError) (field, message string) {
	field = fe.Field()
	attribute := strings.ReplaceAll(field, "_", " ")

	switch fe.Tag() {
	case "required":
		return field, fmt.Sprintf("The %s field is required.", attribute)
	case "email":
		return field, fmt.Sprintf("The %s field must be a valid email address.", attribute)
	case "min":
		return field, fmt.Sprintf("The %s field must be at least %s characters.", attribute, fe.Param())
	case "max":
		return field, fmt.Sprintf("The %s field must not be greater than %s characters.", attribute, fe.Param())
	case "oneof":
		return field, fmt.Sprintf("The selected %s is invalid.", attribute)
	case "eqfield":
		// Laravel reports a failed "confirmed" rule on the original field, not the *_confirmation one.
		original := strings.TrimSuffix(field, "_confirmation")
		return original, fmt.Sprintf("The %s field confirmation does not match.", strings.ReplaceAll(original, "_", " "))
	default:
		return field, fmt.Sprintf("The %s field is invalid.", attribute)
	}
}
