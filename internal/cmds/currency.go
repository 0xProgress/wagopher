// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	currencyCacheTTL  = time.Hour
	maxCurrencyCaches = 32
	maxCurrencyAmount = 1e12
)

type currencyService struct {
	mu       sync.Mutex
	client   *http.Client
	endpoint string
	cache    map[string]cachedCurrencyRates
}

type cachedCurrencyRates struct {
	rates     map[string]float64
	fetchedAt time.Time
}

type currencyAPIResponse struct {
	Base  string             `json:"base"`
	Rates map[string]float64 `json:"rates"`
}

var defaultCurrencyService = newCurrencyService(
	&http.Client{Timeout: 8 * time.Second},
	"https://api.frankfurter.app/latest",
)

func init() {
	Register(&Command{
		Name:     "currency",
		Category: "Utilities",
		Summary:  "Convert currencies using current rates",
		Usage:    "/currency <amount> <from> <to>",
		Examples: []string{"/currency 100 USD NGN"},
		Run:      runCurrency,
	})
}

func newCurrencyService(client *http.Client, endpoint string) *currencyService {
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	return &currencyService{
		client:   client,
		endpoint: endpoint,
		cache:    make(map[string]cachedCurrencyRates),
	}
}

func runCurrency(ctx context.Context, commandCtx *Ctx, args []string) error {
	if len(args) != 3 {
		return commandCtx.Reply("Use /currency <amount> <from> <to>, for example /currency 100 USD NGN.")
	}
	amount, err := strconv.ParseFloat(args[0], 64)
	if err != nil || math.IsNaN(amount) || math.IsInf(amount, 0) || amount < 0 || amount > maxCurrencyAmount {
		return commandCtx.Reply("Enter a valid amount between 0 and 1,000,000,000,000.")
	}
	from, to := strings.ToUpper(args[1]), strings.ToUpper(args[2])
	if !validCurrencyCode(from) || !validCurrencyCode(to) {
		return commandCtx.Reply("Currency codes must be three letters, such as USD or NGN.")
	}
	converted, err := defaultCurrencyService.convert(ctx, amount, from, to)
	if err != nil {
		return commandCtx.Reply("Currency rates are unavailable right now. Please try again later.")
	}
	return commandCtx.Reply(fmt.Sprintf("%.4g %s = %.4g %s", amount, from, converted, to))
}

func (s *currencyService) convert(ctx context.Context, amount float64, from, to string) (float64, error) {
	if amount < 0 || amount > maxCurrencyAmount || math.IsNaN(amount) || math.IsInf(amount, 0) ||
		!validCurrencyCode(from) || !validCurrencyCode(to) {
		return 0, errors.New("currency conversion input is invalid")
	}
	if from == to {
		return amount, nil
	}
	now := time.Now()
	s.mu.Lock()
	cached, ok := s.cache[from]
	if ok && now.Sub(cached.fetchedAt) < currencyCacheTTL {
		rate, found := cached.rates[to]
		s.mu.Unlock()
		if !found {
			return 0, errors.New("currency is unavailable")
		}
		converted := amount * rate
		if math.IsInf(converted, 0) || math.IsNaN(converted) {
			return 0, errors.New("converted amount is invalid")
		}
		return converted, nil
	}
	s.mu.Unlock()

	endpoint, err := url.Parse(s.endpoint)
	if err != nil || endpoint.Scheme != "https" && endpoint.Scheme != "http" || endpoint.Host == "" {
		return 0, errors.New("currency endpoint is invalid")
	}
	query := endpoint.Query()
	query.Set("from", from)
	endpoint.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return 0, fmt.Errorf("create currency request: %w", err)
	}
	response, err := s.client.Do(request)
	if err != nil {
		return 0, fmt.Errorf("request currency rates: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("currency API returned status %d", response.StatusCode)
	}
	var result currencyAPIResponse
	decoder := json.NewDecoder(io.LimitReader(response.Body, 64<<10))
	if err := decoder.Decode(&result); err != nil {
		return 0, fmt.Errorf("decode currency rates: %w", err)
	}
	if result.Base != from || len(result.Rates) == 0 || len(result.Rates) > 256 {
		return 0, errors.New("currency API response is invalid")
	}
	for code, rate := range result.Rates {
		if !validCurrencyCode(code) || rate <= 0 || math.IsNaN(rate) || math.IsInf(rate, 0) || rate > 1e12 {
			return 0, errors.New("currency API returned an invalid rate")
		}
	}
	rate, found := result.Rates[to]
	if !found {
		return 0, errors.New("currency is unavailable")
	}
	s.mu.Lock()
	if len(s.cache) >= maxCurrencyCaches {
		oldestCode := ""
		var oldest time.Time
		for code, entry := range s.cache {
			if oldestCode == "" || entry.fetchedAt.Before(oldest) {
				oldestCode, oldest = code, entry.fetchedAt
			}
		}
		delete(s.cache, oldestCode)
	}
	s.cache[from] = cachedCurrencyRates{rates: result.Rates, fetchedAt: now}
	s.mu.Unlock()
	converted := amount * rate
	if math.IsInf(converted, 0) || math.IsNaN(converted) {
		return 0, errors.New("converted amount is invalid")
	}
	return converted, nil
}

func validCurrencyCode(code string) bool {
	if len(code) != 3 {
		return false
	}
	for _, char := range code {
		if char < 'A' || char > 'Z' {
			return false
		}
	}
	return true
}
