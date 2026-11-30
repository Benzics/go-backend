package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

const maxBodyBytes = 1 << 20

type MalformedRequestError struct {
	Status  int
	Message string
}

func (e *MalformedRequestError) Error() string {
	return e.Message
}

// DecodeAndValidate parses a JSON body into dst and validates it.
// An empty body is treated as {} so missing fields surface as validation errors.
func DecodeAndValidate(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	err := json.NewDecoder(r.Body).Decode(dst)

	var maxBytesErr *http.MaxBytesError
	switch {
	case err == nil, errors.Is(err, io.EOF):
	case errors.As(err, &maxBytesErr):
		return &MalformedRequestError{Status: http.StatusRequestEntityTooLarge, Message: "Request body too large."}
	default:
		return &MalformedRequestError{Status: http.StatusBadRequest, Message: "Request body must be valid JSON."}
	}

	return Validate(dst)
}
