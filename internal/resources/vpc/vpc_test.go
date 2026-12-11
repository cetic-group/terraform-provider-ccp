package vpc

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/cetic-group/terraform-provider-ccp/internal/client"
)

// Régression : `terraform destroy` échouait avec
//
//	HTTP 409 — Le VPC contient des VNets — supprimez-les d'abord
//
// alors que les VNets enfants venaient d'être supprimés. Le Delete du VNet
// poll bien jusqu'au 404 dans la liste du VPC, mais le teardown backend
// (nettoyage réseau) qui lève la précondition « has vnets »
// côté VPC se termine un peu après. Le DELETE du VPC doit donc réessayer sur
// 409 transitoire au lieu d'échouer dur. Cf. incident 2026-06-14.
func TestClassifyVPCDeleteAttempt(t *testing.T) {
	conflict := &client.APIError{
		StatusCode: http.StatusConflict,
		Method:     http.MethodDelete,
		Path:       "/v1/vpcs/abc",
		Detail:     "Le VPC contient des VNets — supprimez-les d'abord",
	}
	notFound := &client.APIError{StatusCode: http.StatusNotFound, Method: http.MethodDelete, Path: "/v1/vpcs/abc"}
	serverErr := &client.APIError{StatusCode: http.StatusInternalServerError, Method: http.MethodDelete, Path: "/v1/vpcs/abc"}
	transport := errors.New("connection refused")

	cases := []struct {
		name      string
		err       error
		wantDone  bool
		wantRetry bool
		wantFatal bool
	}{
		{"accepted", nil, true, false, false},              // 2xx → terminé
		{"already gone", notFound, true, false, false},     // 404 → déjà supprimé, succès
		{"contains vnets", conflict, false, true, false},   // 409 transitoire → réessayer
		{"server error", serverErr, false, false, true},    // 5xx → échec dur
		{"transport error", transport, false, false, true}, // non-API → échec dur
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			done, retry, fatal := classifyVPCDeleteAttempt(c.err)
			if done != c.wantDone {
				t.Errorf("done = %v, want %v", done, c.wantDone)
			}
			if retry != c.wantRetry {
				t.Errorf("retry = %v, want %v", retry, c.wantRetry)
			}
			if (fatal != nil) != c.wantFatal {
				t.Errorf("fatal = %v, wantFatal = %v", fatal, c.wantFatal)
			}
			// Le 409 ne doit jamais remonter comme fatal : sinon le destroy
			// casse au lieu de réessayer (le bug d'origine).
			if c.err == conflict && fatal != nil {
				t.Error("le 409 « contient des VNets » ne doit pas être fatal")
			}
		})
	}
}

// cetic-cloud-platform#2291 : le retrait du testeur CCP Monitor d'un VPC prend
// plusieurs minutes. Ce refus, et lui seul, est réessayé plus longtemps ; le
// délai ordinaire repart quand il cesse.
func TestDeleteRetryingConflicts(t *testing.T) {
	const tick = 10 * time.Millisecond
	testeur := &client.APIError{StatusCode: http.StatusConflict, Code: codeTesterDeleting, Detail: "retrait en cours"}
	autre := &client.APIError{StatusCode: http.StatusConflict, Detail: "contient des VNets"}
	adresses := &client.APIError{StatusCode: http.StatusConflict, Code: "monitor_private_probes_in_vpc"}
	fatal := &client.APIError{StatusCode: http.StatusInternalServerError}

	// phase : refus rendu pendant une durée, puis le suivant ; nil = accepté.
	type phase struct {
		err error
		d   time.Duration
	}
	for _, c := range []struct {
		name   string
		phases []phase
		want   error
	}{
		{"accepté", nil, nil},
		{"testeur au-delà du délai ordinaire", []phase{{testeur, 25 * tick}}, nil},
		{"testeur sans fin", []phase{{testeur, time.Hour}}, testeur},
		{"autre refus au-delà du délai", []phase{{autre, time.Hour}}, autre},
		{"autre code au-delà du délai", []phase{{adresses, 25 * tick}}, adresses},
		{"autre refus bref après le testeur", []phase{{testeur, 25 * tick}, {autre, 3 * tick}}, nil},
		{"autre refus durable après le testeur", []phase{{testeur, 15 * tick}, {autre, time.Hour}}, autre},
		{"erreur serveur", []phase{{fatal, time.Hour}}, fatal},
	} {
		t.Run(c.name, func(t *testing.T) {
			start := time.Now()
			got := deleteRetryingConflicts(context.Background(), tick/5, 10*tick, 60*tick, func(context.Context) error {
				passe := time.Since(start)
				for _, p := range c.phases {
					if passe < p.d {
						return p.err
					}
					passe -= p.d
				}
				return nil
			})
			if got != c.want {
				t.Errorf("reçu %v, attendu %v", got, c.want)
			}
			if c.want == fatal && time.Since(start) > 5*tick {
				t.Error("une erreur fatale ne se réessaie pas")
			}
		})
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := deleteRetryingConflicts(ctx, time.Minute, time.Hour, time.Hour, func(context.Context) error { return testeur }); !errors.Is(err, context.Canceled) {
		t.Errorf("annulation : reçu %v", err)
	}
	if deleteTesterRetryTimeout <= deleteConflictRetryTimeout {
		t.Error("le délai du testeur doit dépasser le délai ordinaire")
	}
}
