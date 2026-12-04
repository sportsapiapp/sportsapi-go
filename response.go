package sportsapi

import (
	"encoding/json"
	"net/http"
)

// Response is an answer's envelope: the typed data and meta, plus the status, the headers and
// the raw body.
type Response[D, M any] struct {
	Data D `json:"data"`
	Meta M `json:"meta"`

	Status int             `json:"-"`
	Header http.Header     `json:"-"`
	Raw    json.RawMessage `json:"-"`
}

// RawResponse is an answer read without a type (Client.Call).
type RawResponse struct {
	Status int
	Header http.Header
	Body   []byte
}

func decode[D, M any](raw *RawResponse) (*Response[D, M], error) {
	r := &Response[D, M]{Status: raw.Status, Header: raw.Header, Raw: raw.Body}
	if err := json.Unmarshal(raw.Body, r); err != nil {
		return nil, &DecodeError{Err: err, Body: raw.Body}
	}
	return r, nil
}

// DecodeError is a 2xx answer whose body does not fit the generated type.
type DecodeError struct {
	Err  error
	Body []byte
}

func (e *DecodeError) Error() string { return "sportsapi: decoding the answer: " + e.Err.Error() }
func (e *DecodeError) Unwrap() error { return e.Err }

// Ptr returns a pointer to v, for the optional fields of a Params struct.
func Ptr[T any](v T) *T { return &v }
