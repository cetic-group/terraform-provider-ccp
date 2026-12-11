package client

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Le code machine d'une erreur structurée est gardé, à côté du message.
func TestAPIErrorCode(t *testing.T) {
	for body, code := range map[string]string{
		`{"detail": {"code": "monitor_private_tester_deleting", "message": "Retrait en cours."}}`: "monitor_private_tester_deleting",
		`{"detail": "texte"}`:          "",
		`{"detail": {"message": "m"}}`: "",
		`{"detail": [{"msg": "x"}]}`:   "",
		`<html>`:                       "",
	} {
		err := parseAPIError(&http.Response{StatusCode: 409, Body: io.NopCloser(strings.NewReader(body))}, "DELETE", "/x")
		err = fmt.Errorf("enveloppé : %w", err)
		if code != "" && (!HasCode(err, code) || !strings.Contains(err.Error(), "Retrait en cours.")) {
			t.Errorf("%s : code %q et message attendus, reçu %v", body, code, err)
		}
		if HasCode(err, "autre") || (code == "" && !HasCode(err, "")) {
			t.Errorf("%s : code inattendu", body)
		}
	}
}
