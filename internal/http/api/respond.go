package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
)

// JSON writes v as a JSON response with the given status code.
func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("encode response", "error", err)
	}
}

// Message writes a {"message": "..."} body, the shape Laravel uses for HTTP exceptions.
func Message(w http.ResponseWriter, status int, message string) {
	JSON(w, status, map[string]string{"message": message})
}

func NoContent(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNoContent)
}

func Unauthenticated(w http.ResponseWriter) {
	Message(w, http.StatusUnauthorized, "Unauthenticated.")
}

func Forbidden(w http.ResponseWriter) {
	Message(w, http.StatusForbidden, "This action is unauthorized.")
}

// Error maps known error types to HTTP responses and logs anything unexpected as a 500.
func Error(w http.ResponseWriter, r *http.Request, err error) {
	var validationErrs ValidationErrors
	var malformed *MalformedRequestError

	switch {
	case errors.As(err, &validationErrs):
		JSON(w, http.StatusUnprocessableEntity, validationErrs.Response())
	case errors.As(err, &malformed):
		Message(w, malformed.Status, malformed.Message)
	default:
		slog.ErrorContext(r.Context(), "internal server error", "error", err, "path", r.URL.Path)
		Message(w, http.StatusInternalServerError, "Server Error")
	}
}
