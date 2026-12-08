package provisioning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

var (
	ErrSMSBlocked = errors.New("sms provider: number blocked or too many guesses")
	ErrSMSTimeout = errors.New("sms provider: otp polling timed out")
)

// NumberOrder represents a 20-minute disposable number order from an SMS provider.
type NumberOrder struct {
	OrderID     string `json:"order_id"`
	PhoneNumber string `json:"phone_number"`
	Country     string `json:"country"`
	Operator    string `json:"operator"`
	Provider    string `json:"provider"`
}

// SmsProvider abstracts disposable SMS number acquisition, OTP polling, and cancellation.
type SmsProvider interface {
	Name() string
	BuyNumber(ctx context.Context, country, operator string) (*NumberOrder, error)
	PollOTP(ctx context.Context, orderID string, timeout, interval time.Duration) (string, error)
	CancelOrder(ctx context.Context, orderID string) error
}

// FiveSimProvider implements SmsProvider for 5sim.net.
type FiveSimProvider struct {
	BaseURL string
	APIKey  string
	Client  *http.Client
}

func NewFiveSimFromEnv() *FiveSimProvider {
	base := os.Getenv("FIVESIM_BASE_URL")
	if base == "" {
		base = "https://5sim.net/v1"
	}
	return &FiveSimProvider{
		BaseURL: strings.TrimRight(base, "/"),
		APIKey:  os.Getenv("FIVESIM_API_KEY"),
		Client:  &http.Client{Timeout: 15 * time.Second},
	}
}

func (p *FiveSimProvider) Name() string { return "5sim" }

func (p *FiveSimProvider) BuyNumber(ctx context.Context, country, operator string) (*NumberOrder, error) {
	if p.APIKey == "" {
		return nil, errors.New("FIVESIM_API_KEY not configured")
	}
	if operator == "" {
		operator = "any"
	}
	endpoint := fmt.Sprintf("%s/user/buy/activation/%s/%s/whatsapp", p.BaseURL, url.PathEscape(country), url.PathEscape(operator))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+p.APIKey)
	req.Header.Set("Accept", "application/json")

	resp, err := p.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("5sim buy failed (%d): %s", resp.StatusCode, string(body))
	}
	var out struct {
		ID       int64  `json:"id"`
		Phone    string `json:"phone"`
		Country  string `json:"country"`
		Operator string `json:"operator"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	return &NumberOrder{
		OrderID:     strconv.FormatInt(out.ID, 10),
		PhoneNumber: out.Phone,
		Country:     out.Country,
		Operator:    out.Operator,
		Provider:    p.Name(),
	}, nil
}

func (p *FiveSimProvider) PollOTP(ctx context.Context, orderID string, timeout, interval time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		endpoint := fmt.Sprintf("%s/user/check/%s", p.BaseURL, url.PathEscape(orderID))
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("Authorization", "Bearer "+p.APIKey)
		resp, err := p.Client.Do(req)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			var out struct {
				Status string `json:"status"`
				SMS    []struct {
					Code string `json:"code"`
				} `json:"sms"`
			}
			if json.Unmarshal(body, &out) == nil {
				if out.Status == "BANNED" || out.Status == "CANCELED" {
					return "", ErrSMSBlocked
				}
				if len(out.SMS) > 0 && out.SMS[0].Code != "" {
					return out.SMS[0].Code, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(interval):
		}
	}
	return "", ErrSMSTimeout
}

func (p *FiveSimProvider) CancelOrder(ctx context.Context, orderID string) error {
	endpoint := fmt.Sprintf("%s/user/cancel/%s", p.BaseURL, url.PathEscape(orderID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.APIKey)
	resp, err := p.Client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// HeroSMSProvider implements SmsProvider for HeroSMS (SMS-Activate compatible API).
type HeroSMSProvider struct {
	BaseURL string
	APIKey  string
	Client  *http.Client
}

func NewHeroSMSFromEnv() *HeroSMSProvider {
	base := os.Getenv("HEROSMS_BASE_URL")
	if base == "" {
		base = "https://hero-sms.com/stubs/handler_api.php"
	}
	return &HeroSMSProvider{
		BaseURL: base,
		APIKey:  os.Getenv("HEROSMS_API_KEY"),
		Client:  &http.Client{Timeout: 15 * time.Second},
	}
}

func (p *HeroSMSProvider) Name() string { return "herosms" }

func (p *HeroSMSProvider) BuyNumber(ctx context.Context, country, operator string) (*NumberOrder, error) {
	if p.APIKey == "" {
		return nil, errors.New("HEROSMS_API_KEY not configured")
	}
	q := url.Values{}
	q.Set("api_key", p.APIKey)
	q.Set("action", "getNumber")
	q.Set("service", "wa")
	q.Set("country", country)
	if operator != "" {
		q.Set("operator", operator)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.BaseURL+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := p.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	text := strings.TrimSpace(string(body))
	if !strings.HasPrefix(text, "ACCESS_NUMBER:") {
		return nil, fmt.Errorf("herosms buy failed: %s", text)
	}
	parts := strings.Split(text, ":")
	if len(parts) < 3 {
		return nil, fmt.Errorf("herosms invalid response: %s", text)
	}
	return &NumberOrder{
		OrderID:     parts[1],
		PhoneNumber: parts[2],
		Country:     country,
		Operator:    operator,
		Provider:    p.Name(),
	}, nil
}

func (p *HeroSMSProvider) PollOTP(ctx context.Context, orderID string, timeout, interval time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		q := url.Values{}
		q.Set("api_key", p.APIKey)
		q.Set("action", "getStatus")
		q.Set("id", orderID)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.BaseURL+"?"+q.Encode(), nil)
		if err != nil {
			return "", err
		}
		resp, err := p.Client.Do(req)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			text := strings.TrimSpace(string(body))
			if strings.HasPrefix(text, "STATUS_OK:") {
				return strings.TrimPrefix(text, "STATUS_OK:"), nil
			}
			if text == "STATUS_CANCEL" {
				return "", ErrSMSBlocked
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(interval):
		}
	}
	return "", ErrSMSTimeout
}

func (p *HeroSMSProvider) CancelOrder(ctx context.Context, orderID string) error {
	q := url.Values{}
	q.Set("api_key", p.APIKey)
	q.Set("action", "setStatus")
	q.Set("status", "8")
	q.Set("id", orderID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.BaseURL+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	resp, err := p.Client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}
