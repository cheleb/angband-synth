package fakeupstream

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// gemini is Google's Gemini API as agy calls it (plans/antigravity-harness.md, 18a): a person's key in X-Goog-Api-Key,
// and a model's answer, whole or streamed. A key elsewhere (?key=) is refused, as angband-authz never swaps one there.
func (f *Fake) gemini(w http.ResponseWriter, r *http.Request) {
	switch k := r.Header.Get("X-Goog-Api-Key"); {
	case k == "":
		geminiError(w, http.StatusForbidden, "PERMISSION_DENIED", "Method doesn't allow unregistered callers (callers without established identity).")
		return
	case !slices.Contains(f.cfg.GeminiKeys, k):
		geminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "API key not valid. Please pass a valid API key.")
		return
	}
	model, method, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v1beta/models/"), ":")
	answer := map[string]any{
		"candidates":    []any{map[string]any{"index": 0, "finishReason": "STOP", "content": map[string]any{"role": "model", "parts": []any{map[string]string{"text": "PONG"}}}}},
		"usageMetadata": map[string]int{"promptTokenCount": 5, "candidatesTokenCount": 1, "totalTokenCount": 6},
		"modelVersion":  model,
	}
	switch {
	case r.Method == http.MethodPost && method == "generateContent":
		writeJSON(w, http.StatusOK, answer)
	case r.Method == http.MethodPost && method == "streamGenerateContent":
		b, _ := json.Marshal(answer)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: %s\r\n\r\n", b)
	default:
		geminiError(w, http.StatusNotFound, "NOT_FOUND", "fake upstream: "+r.Method+" "+r.URL.Path)
	}
}

func geminiError(w http.ResponseWriter, code int, status, msg string) {
	writeJSON(w, code, map[string]any{"error": map[string]any{"code": code, "message": msg, "status": status}})
}
