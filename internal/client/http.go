package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

type APIClient struct {
	BaseURL    string
	httpClient *http.Client
	tokenMu    sync.RWMutex
	token      string
	sessionID  string
}

type User struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

type LoginResponse struct {
	Token string `json:"token"`
	User  User   `json:"user"`
}

type APIError struct {
	Code       string
	Message    string
	StatusCode int
	Current    *ReadingProgress
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return http.StatusText(e.StatusCode)
}

func NewAPIClient(baseURL string) *APIClient {
	return &APIClient{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{Timeout: 5 * time.Second},
	}
}

func (c *APIClient) SetToken(token string) {
	c.tokenMu.Lock()
	if c.token != token {
		c.sessionID = ""
	}
	c.token = token
	c.tokenMu.Unlock()
}

func (c *APIClient) SetSyncSession(token, id string) {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	if token != "" && c.token == token {
		c.sessionID = id
	}
}

func (c *APIClient) Health(ctx context.Context) error {
	resp, err := c.request(ctx, http.MethodGet, "/api/health", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return decodeAPIError(resp)
	}
	return nil
}

func (c *APIClient) Register(ctx context.Context, username, email, password string) (User, error) {
	var result struct {
		User User `json:"user"`
	}
	resp, err := c.request(ctx, http.MethodPost, "/api/auth/register", map[string]string{
		"username": username,
		"email":    email,
		"password": password,
	})
	if err != nil {
		return User{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return User{}, decodeAPIError(resp)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return User{}, fmt.Errorf("decode register response: %w", err)
	}
	return result.User, nil
}

func (c *APIClient) Login(ctx context.Context, username, password string) (LoginResponse, error) {
	var result LoginResponse
	resp, err := c.request(ctx, http.MethodPost, "/api/auth/login", map[string]string{
		"username": username,
		"password": password,
	})
	if err != nil {
		return LoginResponse{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return LoginResponse{}, decodeAPIError(resp)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return LoginResponse{}, fmt.Errorf("decode login response: %w", err)
	}
	if result.Token == "" {
		return LoginResponse{}, fmt.Errorf("login response did not include a token")
	}
	c.SetToken(result.Token)
	return result, nil
}

func (c *APIClient) Me(ctx context.Context) (User, error) {
	var result User
	resp, err := c.request(ctx, http.MethodGet, "/api/me", nil)
	if err != nil {
		return User{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return User{}, decodeAPIError(resp)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return User{}, fmt.Errorf("decode account response: %w", err)
	}
	return result, nil
}

func (c *APIClient) request(ctx context.Context, method, path string, payload any) (*http.Response, error) {
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("encode request: %w", err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.tokenMu.RLock()
	token := c.token
	sessionID := c.sessionID
	c.tokenMu.RUnlock()
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
		if sessionID != "" && strings.HasPrefix(path, "/api/library") {
			req.Header.Set("X-Session-ID", sessionID)
		}
	}
	return c.httpClient.Do(req)
}

func decodeAPIError(resp *http.Response) error {
	defer resp.Body.Close()
	var envelope struct {
		Current *ReadingProgress `json:"current"`
		Error   struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&envelope)
	return &APIError{
		Code:       envelope.Error.Code,
		Message:    envelope.Error.Message,
		StatusCode: resp.StatusCode,
		Current:    envelope.Current,
	}
}
