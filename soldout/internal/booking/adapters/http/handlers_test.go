package http

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/nikolaysavelev/soldout/internal/booking/api"
)

type priceService struct {
	api.Service
	hold api.Hold
	err  error
}

func (s *priceService) CreateHold(context.Context, api.CreateHoldInput) (api.Hold, error) {
	return s.hold, s.err
}
func (s *priceService) GetHold(context.Context, uuid.UUID) (api.Hold, error) { return s.hold, s.err }

func TestHoldPriceContract(t *testing.T) {
	svc := &priceService{hold: api.Hold{ID: uuid.New(), PriceMinor: 210000}}
	r := chi.NewRouter()
	New(svc).Mount(r)
	for _, tc := range []struct {
		method, path, body string
		status             int
		err                error
	}{
		{"POST", "/v1/holds", `{"seat_id":1}`, 201, nil},
		{"GET", "/v1/holds/" + svc.hold.ID.String(), "", 200, nil},
		{"POST", "/v1/holds", `{"price_minor":1}`, 400, nil},
		{"POST", "/v1/holds", `{"seat_id":1}`, 503, api.ErrPricingUnavailable},
	} {
		svc.err = tc.err
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
		if w.Code != tc.status {
			t.Fatalf("%s %s: %d %s", tc.method, tc.path, w.Code, w.Body)
		}
		if w.Code < 300 {
			var body struct {
				Price int64 `json:"price_minor"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Price != 210000 {
				t.Errorf("неверная цена: %s", w.Body)
			}
		}
	}
}

func TestHoldConflictCodes(t *testing.T) {
	svc := &priceService{}
	r := chi.NewRouter()
	New(svc).Mount(r)
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{api.ErrSeatHeld, 409, "seat_held"},
		{api.ErrSeatSold, 409, "seat_sold"},
		{api.ErrPricingUnavailable, 503, "pricing_unavailable"},
	} {
		svc.err = tc.err
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/v1/holds", strings.NewReader(`{"seat_id":1}`)))
		var body struct{ Error struct{ Code string } }
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != tc.status || body.Error.Code != tc.code {
			t.Errorf("%s: %d %s", tc.code, w.Code, w.Body)
		}
	}
}
