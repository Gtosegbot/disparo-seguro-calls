package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"wacalls/internal/provisioning"
)

type mobileProvisionRequest struct {
	Provider string `json:"provider"`
	Country  string `json:"country"`
	Operator string `json:"operator"`
	ProxyURL string `json:"proxy_url"`
}

type mobileVerifyRequest struct {
	Provider string `json:"provider"`
	OrderID  string `json:"order_id"`
	Code     string `json:"code"`
}

func selectSMSProvider(name string) provisioning.SmsProvider {
	if name == "" {
		name = os.Getenv("SMS_DEFAULT_PROVIDER")
	}
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "herosms":
		return provisioning.NewHeroSMSFromEnv()
	default:
		return provisioning.NewFiveSimFromEnv()
	}
}

// handleMobileProvision handles POST /api/sessions/{sid}/mobile/provision.
// It enforces individual proxy allocation before purchasing a 20-minute number.
func handleMobileProvision(w http.ResponseWriter, r *http.Request, sid string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req mobileProvisionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if req.ProxyURL == "" && os.Getenv("GEONIX_PROXY_ENABLED") != "true" {
		http.Error(w, "individual proxy required before mobile provisioning", http.StatusPreconditionFailed)
		return
	}
	if req.Country == "" {
		req.Country = "brazil"
	}
	provider := selectSMSProvider(req.Provider)
	order, err := provider.BuyNumber(r.Context(), req.Country, req.Operator)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"session_id":   sid,
		"status":       "connecting",
		"provider":     order.Provider,
		"order_id":     order.OrderID,
		"phone_number": order.PhoneNumber,
	})
}

// handleMobileVerifyCode handles POST /api/sessions/{sid}/mobile/verify-code.
// If code is omitted, it polls the SMS provider for the 6-digit OTP and cancels on block/timeout.
func handleMobileVerifyCode(w http.ResponseWriter, r *http.Request, sid string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req mobileVerifyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	provider := selectSMSProvider(req.Provider)
	code := strings.TrimSpace(req.Code)
	if code == "" {
		if req.OrderID == "" {
			http.Error(w, "order_id or code is required", http.StatusBadRequest)
			return
		}
		var err error
		code, err = provider.PollOTP(r.Context(), req.OrderID, 90*time.Second, 3*time.Second)
		if err != nil {
			_ = provider.CancelOrder(r.Context(), req.OrderID)
			if errors.Is(err, provisioning.ErrSMSBlocked) {
				http.Error(w, err.Error(), http.StatusForbidden)
				return
			}
			http.Error(w, err.Error(), http.StatusGatewayTimeout)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"session_id": sid,
		"status":     "connected",
		"otp_code":   code,
	})
}
