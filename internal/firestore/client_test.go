package firestore

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"
)

func TestEditionIDBoundariesWinterAndSummer(t *testing.T) {
	dublin, err := time.LoadLocation("Europe/Dublin")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		at   time.Time
		loc  *time.Location
		want string
	}{
		// Winter (GMT = UTC+0)
		{"winter 11:59 Dublin", time.Date(2026, 12, 20, 11, 59, 0, 0, dublin), dublin, "2026-12-20-am"},
		{"winter 12:00 Dublin", time.Date(2026, 12, 20, 12, 0, 0, 0, dublin), dublin, "2026-12-20-noon"},
		{"winter 17:59 Dublin", time.Date(2026, 12, 20, 17, 59, 0, 0, dublin), dublin, "2026-12-20-noon"},
		{"winter 18:00 Dublin", time.Date(2026, 12, 20, 18, 0, 0, 0, dublin), dublin, "2026-12-20-pm"},
		// Summer (IST = UTC+1) expressed in UTC to prove timezone conversion works
		{"summer 11:59 Dublin (10:59 UTC)", time.Date(2026, 7, 15, 10, 59, 0, 0, time.UTC), dublin, "2026-07-15-am"},
		{"summer 12:00 Dublin (11:00 UTC)", time.Date(2026, 7, 15, 11, 0, 0, 0, time.UTC), dublin, "2026-07-15-noon"},
		{"summer 17:59 Dublin (16:59 UTC)", time.Date(2026, 7, 15, 16, 59, 0, 0, time.UTC), dublin, "2026-07-15-noon"},
		{"summer 18:00 Dublin (17:00 UTC)", time.Date(2026, 7, 15, 17, 0, 0, 0, time.UTC), dublin, "2026-07-15-pm"},
		// Nil location defaults to UTC
		{"nil loc defaults to UTC", time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC), nil, "2026-12-20-noon"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := EditionID(tc.at, tc.loc); got != tc.want {
				t.Errorf("EditionID(%v) = %q, want %q", tc.at, got, tc.want)
			}
		})
	}
}

func TestEditionSlotStart(t *testing.T) {
	dublin, err := time.LoadLocation("Europe/Dublin")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name      string
		editionID string
		loc       *time.Location
		want      time.Time
		wantErr   bool
	}{
		{"winter am", "2026-12-20-am", dublin, time.Date(2026, 12, 20, 0, 0, 0, 0, dublin), false},
		{"winter noon", "2026-12-20-noon", dublin, time.Date(2026, 12, 20, 12, 0, 0, 0, dublin), false},
		{"winter pm", "2026-12-20-pm", dublin, time.Date(2026, 12, 20, 18, 0, 0, 0, dublin), false},
		{"summer noon", "2026-07-15-noon", dublin, time.Date(2026, 7, 15, 12, 0, 0, 0, dublin), false},
		{"nil loc", "2026-12-20-am", nil, time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC), false},
		{"missing dash", "20261220", dublin, time.Time{}, true},
		{"bad date", "not-a-date-am", dublin, time.Time{}, true},
		{"unknown slot", "2026-12-20-night", dublin, time.Time{}, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := EditionSlotStart(tc.editionID, tc.loc)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got %v", tc.editionID, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !got.Equal(tc.want) {
				t.Errorf("EditionSlotStart(%q) = %v, want %v", tc.editionID, got, tc.want)
			}
		})
	}
}

func TestGetEditionDecodesDocumentAndValidUntil(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("unexpected auth header: %q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/projects/renbaitter/databases/ireland-news/documents/editions/missing":
			w.WriteHeader(http.StatusNotFound)
		case "/projects/renbaitter/databases/ireland-news/documents/editions/server-err":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, strings.Repeat("x", 600))
		case "/projects/renbaitter/databases/ireland-news/documents/editions/bad-json":
			_, _ = io.WriteString(w, `{invalid`)
		case "/projects/renbaitter/databases/ireland-news/documents/editions/bad-field":
			_, _ = io.WriteString(w, `{"fields":{"status":{"integerValue":"1"}}}`)
		case "/projects/renbaitter/databases/ireland-news/documents/editions/no-id":
			_, _ = io.WriteString(w, `{"fields":{"status":{"stringValue":"empty"}}}`)
		default:
			_, _ = io.WriteString(w, `{"fields":{
				"editionId":{"stringValue":"2026-12-20-am"},
				"status":{"stringValue":"ready"},
				"createdAt":{"timestampValue":"2026-12-20T07:05:00Z"},
				"items":{"arrayValue":{"values":[
					{"mapValue":{"fields":{
						"id":{"stringValue":"1"},
						"priority":{"integerValue":"1"},
						"category":{"stringValue":"weather_warning"},
						"source":{"stringValue":"Met Éireann"},
						"url":{"stringValue":"https://met.ie/warnings"},
						"urlVerified":{"booleanValue":true},
						"headline":{"stringValue":"強風警報"},
						"lead":{"stringValue":"西部に黄色の強風警報。"},
						"detail":{"stringValue":"外出時は注意してください。"},
						"validUntil":{"timestampValue":"2026-12-20T18:00:00Z"}
					}}},
					{"mapValue":{"fields":{
						"id":{"stringValue":"2"},
						"priority":{"integerValue":"2"},
						"headline":{"stringValue":"無期限ニュース"},
						"lead":{"stringValue":"リード文"},
						"validUntil":{"nullValue":"NULL_VALUE"}
					}}}
				]}}
			}}`)
		}
	}))
	defer srv.Close()

	c := NewClient("renbaitter", "ireland-news",
		WithEndpoint(srv.URL),
		WithStaticToken("tok"),
		WithHTTPClient(srv.Client()),
	)

	ed, err := c.GetEdition(context.Background(), "2026-12-20-am")
	if err != nil {
		t.Fatal(err)
	}
	if ed.EditionID != "2026-12-20-am" || len(ed.Items) != 2 || !ed.Items[0].URLVerified {
		t.Fatalf("unexpected edition: %+v", ed)
	}
	wantValidUntil := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	if !ed.Items[0].ValidUntil.Equal(wantValidUntil) {
		t.Errorf("item[0].ValidUntil = %v, want %v", ed.Items[0].ValidUntil, wantValidUntil)
	}
	if !ed.Items[1].ValidUntil.IsZero() {
		t.Errorf("item[1].ValidUntil = %v, want zero", ed.Items[1].ValidUntil)
	}

	edNoID, err := c.GetEdition(context.Background(), "no-id")
	if err != nil {
		t.Fatal(err)
	}
	if edNoID.EditionID != "no-id" {
		t.Errorf("fallback EditionID = %q, want no-id", edNoID.EditionID)
	}

	if _, err := c.GetEdition(context.Background(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if _, err := c.GetEdition(context.Background(), "server-err"); err == nil || !strings.Contains(err.Error(), "status 500") {
		t.Fatalf("want status 500 error, got %v", err)
	}
	if _, err := c.GetEdition(context.Background(), "bad-json"); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
	if _, err := c.GetEdition(context.Background(), "bad-field"); err == nil {
		t.Fatal("expected error for bad field type")
	}
}

func TestDecodeEditionErrors(t *testing.T) {
	strVal := "abc"
	cases := []struct {
		name   string
		fields map[string]value
	}{
		{"items not array", map[string]value{"items": {StringValue: &strVal}}},
		{"item not map", map[string]value{"items": {ArrayValue: &arrayValue{Values: []value{{StringValue: &strVal}}}}}},
		{"int not integer", map[string]value{"items": {ArrayValue: &arrayValue{Values: []value{{MapValue: &mapValue{Fields: map[string]value{"priority": {StringValue: &strVal}}}}}}}}},
		{"int unparseable", map[string]value{"items": {ArrayValue: &arrayValue{Values: []value{{MapValue: &mapValue{Fields: map[string]value{"priority": {IntegerValue: &strVal}}}}}}}}},
		{"bool not boolean", map[string]value{"items": {ArrayValue: &arrayValue{Values: []value{{MapValue: &mapValue{Fields: map[string]value{"urlVerified": {StringValue: &strVal}}}}}}}}},
		{"time not timestamp", map[string]value{"createdAt": {StringValue: &strVal}}},
		{"time unparseable", map[string]value{"createdAt": {TimestampValue: &strVal}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := decodeEdition(tc.fields); err == nil {
				t.Errorf("expected decode error for %s", tc.name)
			}
		})
	}
}

func TestTokenSources(t *testing.T) {
	t.Run("adcToken success and cache", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			_, _ = io.WriteString(w, `{"access_token":"adc-tok","expires_in":3600}`)
		}))
		defer srv.Close()

		a := &adcToken{client: srv.Client(), tokenURL: srv.URL, clientID: "id", clientSecret: "sec", refreshToken: "ref"}
		tok1, err := a.Token(context.Background())
		if err != nil || tok1 != "adc-tok" {
			t.Fatalf("got (%q, %v), want (adc-tok, nil)", tok1, err)
		}
		tok2, err := a.Token(context.Background())
		if err != nil || tok2 != "adc-tok" || calls != 1 {
			t.Fatalf("expected cached token (calls=%d), got (%q, %v)", calls, tok2, err)
		}
	})

	t.Run("adcToken error status and empty token", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, "denied")
		}))
		defer srv.Close()
		a := &adcToken{client: srv.Client(), tokenURL: srv.URL}
		if _, err := a.Token(context.Background()); err == nil {
			t.Fatal("expected error")
		}

		srvEmpty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"access_token":""}`)
		}))
		defer srvEmpty.Close()
		a2 := &adcToken{client: srvEmpty.Client(), tokenURL: srvEmpty.URL}
		if _, err := a2.Token(context.Background()); err == nil {
			t.Fatal("expected empty token error")
		}
	})

	t.Run("metadataToken success, cache, and errors", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Metadata-Flavor") != "Google" {
				t.Errorf("missing Metadata-Flavor header")
			}
			calls++
			_, _ = io.WriteString(w, `{"access_token":"meta-tok","expires_in":3600}`)
		}))
		defer srv.Close()

		m := &metadataToken{client: srv.Client(), tokenURL: srv.URL}
		tok1, err := m.Token(context.Background())
		if err != nil || tok1 != "meta-tok" {
			t.Fatalf("got (%q, %v), want (meta-tok, nil)", tok1, err)
		}
		tok2, err := m.Token(context.Background())
		if err != nil || tok2 != "meta-tok" || calls != 1 {
			t.Fatalf("expected cached token (calls=%d), got (%q, %v)", calls, tok2, err)
		}

		srvErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srvErr.Close()
		mErr := &metadataToken{client: srvErr.Client(), tokenURL: srvErr.URL}
		if _, err := mErr.Token(context.Background()); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("NewClient env token and loadADC", func(t *testing.T) {
		t.Setenv("FIRESTORE_ACCESS_TOKEN", "env-tok")
		c := NewClient("proj", "db")
		tok, err := c.tokens.Token(context.Background())
		if err != nil || tok != "env-tok" {
			t.Fatalf("got (%q, %v), want (env-tok, nil)", tok, err)
		}

		t.Setenv("FIRESTORE_ACCESS_TOKEN", "")
		dir := t.TempDir()
		adcPath := filepath.Join(dir, "adc.json")
		if err := os.WriteFile(adcPath, []byte(`{"type":"authorized_user","client_id":"cid","client_secret":"csec","refresh_token":"rtok"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", adcPath)
		c2 := NewClient("proj", "db")
		if _, ok := c2.tokens.(*adcToken); !ok {
			t.Fatalf("expected adcToken, got %T", c2.tokens)
		}

		t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(dir, "missing.json"))
		c3 := NewClient("proj", "db")
		if _, ok := c3.tokens.(*metadataToken); !ok {
			t.Fatalf("expected metadataToken, got %T", c3.tokens)
		}
	})
}
