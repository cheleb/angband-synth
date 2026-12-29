package fakeupstream

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGemini(t *testing.T) {
	f := New(Config{GeminiKeys: []string{"AIzaReal"}})
	const model = "/v1beta/models/gemini-3.6-flash:"
	for name, c := range map[string]struct {
		path, key string
		code      int
		body      string
	}{
		"streamed":        {model + "streamGenerateContent?alt=sse", "AIzaReal", http.StatusOK, "data: {"},
		"whole":           {model + "generateContent", "AIzaReal", http.StatusOK, "PONG"},
		"a placeholder":   {model + "generateContent", "ANGBAND_PH_GEMINI_API_KEY", http.StatusBadRequest, "API key not valid"},
		"no key":          {model + "generateContent", "", http.StatusForbidden, "unregistered callers"},
		"key in the path": {model + "generateContent?key=AIzaReal", "", http.StatusForbidden, "unregistered callers"},
		"another method":  {model + "countTokens", "AIzaReal", http.StatusNotFound, "NOT_FOUND"},
	} {
		r := httptest.NewRequest(http.MethodPost, "https://generativelanguage.googleapis.com"+c.path, strings.NewReader("{}"))
		if c.key != "" {
			r.Header.Set("X-Goog-Api-Key", c.key)
		}
		w := httptest.NewRecorder()
		f.ServeHTTP(w, r)
		if w.Code != c.code || !strings.Contains(w.Body.String(), c.body) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}
