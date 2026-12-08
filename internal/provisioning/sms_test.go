package provisioning

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestFiveSimProvider_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user/buy/activation/brazil/any/whatsapp":
			w.Write([]byte(`{"id":12345,"phone":"+5511999990000","country":"brazil","operator":"any"}`))
		case "/user/check/12345":
			w.Write([]byte(`{"status":"RECEIVED","sms":[{"code":"654321"}]}`))
		case "/user/cancel/12345":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := &FiveSimProvider{BaseURL: srv.URL, APIKey: "test-key", Client: srv.Client()}
	order, err := p.BuyNumber(context.Background(), "brazil", "any")
	if err != nil {
		t.Fatalf("BuyNumber failed: %v", err)
	}
	if order.OrderID != "12345" || order.PhoneNumber != "+5511999990000" {
		t.Fatalf("unexpected order: %+v", order)
	}
	code, err := p.PollOTP(context.Background(), order.OrderID, 500*time.Millisecond, 10*time.Millisecond)
	if err != nil || code != "654321" {
		t.Fatalf("PollOTP failed: code=%q err=%v", code, err)
	}
	if err := p.CancelOrder(context.Background(), order.OrderID); err != nil {
		t.Fatalf("CancelOrder failed: %v", err)
	}
}

func TestHeroSMSProvider_SuccessAndTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := r.URL.Query().Get("action")
		switch action {
		case "getNumber":
			w.Write([]byte("ACCESS_NUMBER:998877:5511988887777"))
		case "getStatus":
			if r.URL.Query().Get("id") == "998877" {
				w.Write([]byte("STATUS_OK:112233"))
			} else {
				w.Write([]byte("STATUS_WAIT_CODE"))
			}
		case "setStatus":
			w.Write([]byte("ACCESS_CANCEL"))
		}
	}))
	defer srv.Close()

	p := &HeroSMSProvider{BaseURL: srv.URL, APIKey: "test-key", Client: srv.Client()}
	order, err := p.BuyNumber(context.Background(), "73", "")
	if err != nil {
		t.Fatalf("BuyNumber failed: %v", err)
	}
	if order.OrderID != "998877" {
		t.Fatalf("unexpected order: %+v", order)
	}
	code, err := p.PollOTP(context.Background(), order.OrderID, 500*time.Millisecond, 10*time.Millisecond)
	if err != nil || code != "112233" {
		t.Fatalf("PollOTP failed: code=%q err=%v", code, err)
	}
	_, err = p.PollOTP(context.Background(), "000", 50*time.Millisecond, 10*time.Millisecond)
	if err != ErrSMSTimeout {
		t.Fatalf("expected ErrSMSTimeout, got %v", err)
	}
}
