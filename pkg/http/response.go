package httpx

import (
	"encoding/json"
	"net/http"
)

// Every TruckMoov service answers with these bodies; contract_test.go fails
// when a handler writes JSON any other way.

type SuccessBody struct {
	Status  bool      `json:"status"`
	Message string    `json:"message"`
	Data    any       `json:"data"`
	Meta    *PageMeta `json:"meta,omitempty"`
}

type ErrorBody struct {
	Status     bool     `json:"status"`
	Message    string   `json:"message"`
	Error      string   `json:"error"`
	StatusCode int      `json:"statusCode"`
	Errors     []string `json:"errors,omitempty"`
}

func WriteOK(w http.ResponseWriter, status int, data any) {
	WriteSuccess(w, status, "success", data)
}

func WritePage(w http.ResponseWriter, status int, data any, meta PageMeta) {
	writeJSON(w, status, SuccessBody{Status: true, Message: "success", Data: data, Meta: &meta})
}

func WriteSuccess(w http.ResponseWriter, status int, message string, data any) {
	writeJSON(w, status, SuccessBody{Status: true, Message: message, Data: data})
}

// WriteError's message is the one line a client shows; details list every problem.
func WriteError(w http.ResponseWriter, status int, message string, details ...string) {
	writeJSON(w, status, ErrorBody{
		Status:     false,
		Message:    message,
		Error:      http.StatusText(status),
		StatusCode: status,
		Errors:     details,
	})
}

// NotFound answers unknown paths and refusals alike, so the two cannot be told apart.
func NotFound(w http.ResponseWriter, _ *http.Request) {
	WriteError(w, http.StatusNotFound, "not found")
}

// WriteDocument and WriteHTML bypass the envelope, for specs and the Swagger UI only.
func WriteDocument(w http.ResponseWriter, document any) {
	writeJSON(w, http.StatusOK, document)
}

func WriteHTML(w http.ResponseWriter, page string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(page)) // headers are sent; a client gone mid-body cannot be told
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body) // headers are sent; a client gone mid-body cannot be told
}
