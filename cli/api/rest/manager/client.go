// Package manager is the typed client for the Manager REST API; openapi.yaml is the contract.
package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"time"

	"github.com/oapi-codegen/runtime"
)

const (
	Kill  SandboxLifecycleOnTimeout = "kill"
	Pause SandboxLifecycleOnTimeout = "pause"
)

func (e SandboxLifecycleOnTimeout) Valid() bool {
	switch e {
	case Kill:
		return true
	case Pause:
		return true
	default:
		return false
	}
}

const (
	Paused  SandboxState = "paused"
	Running SandboxState = "running"
)

func (e SandboxState) Valid() bool {
	switch e {
	case Paused:
		return true
	case Running:
		return true
	default:
		return false
	}
}

type Error struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

type NewSandbox struct {
	// BuildID Optional pinned build; defaults to the latest build of the selected template.
	BuildID    *string            `json:"buildID,omitempty"`
	EnvVars    *map[string]string `json:"envVars,omitempty"`
	Lifecycle  *SandboxLifecycle  `json:"lifecycle,omitempty"`
	Metadata   *map[string]string `json:"metadata,omitempty"`
	Network    *SandboxNetwork    `json:"network,omitempty"`
	TemplateID string             `json:"templateID"`
	Timeout    *int32             `json:"timeout,omitempty"`
}

type SandboxNetwork struct {
	// AllowPublicTraffic Whether the sandbox may send and receive public network traffic.
	AllowPublicTraffic bool `json:"allowPublicTraffic"`
}

type Sandbox struct {
	ConnectToken *string `json:"connectToken,omitempty"`
	CpuCount     int32   `json:"cpuCount"`
	DiskSizeMB   int32   `json:"diskSizeMB"`

	// Domain Complete EnvD HTTPS endpoint for this sandbox. Paused sandboxes do not include connection credentials.
	Domain *string `json:"domain,omitempty"`

	// EndAt Running deadline. Null while paused; paused sandboxes have no Manager retention deadline.
	EndAt           *time.Time         `json:"endAt"`
	Lifecycle       SandboxLifecycle   `json:"lifecycle"`
	MemoryMB        int32              `json:"memoryMB"`
	Metadata        *map[string]string `json:"metadata,omitempty"`
	SandboxID       string             `json:"sandboxID"`
	StartedAt       time.Time          `json:"startedAt"`
	State           SandboxState       `json:"state"`
	TemplateID      string             `json:"templateID"`
	TokenExpiration *int64             `json:"tokenExpiration,omitempty"`
	TunnelId        *string            `json:"tunnelId,omitempty"`
}

type SandboxLifecycle struct {
	AutoResume bool                      `json:"autoResume"`
	OnTimeout  SandboxLifecycleOnTimeout `json:"onTimeout"`
}

type SandboxLifecycleOnTimeout string

type SandboxState string

type Template struct {
	Aliases    []string `json:"aliases"`
	BuildID    string   `json:"buildID"`
	CpuCount   int32    `json:"cpuCount"`
	DiskSizeMB int32    `json:"diskSizeMB"`
	MemoryMB   int32    `json:"memoryMB"`
	Name       string   `json:"name"`
	TemplateID string   `json:"templateID"`
}

type TimeoutOption struct {
	Timeout *int32 `json:"timeout,omitempty"`
}

type SandboxID = string

type BadRequest = Error

type Conflict = Error

type Forbidden = Error

type NotFound = Error

type RateLimited = Error

type Unauthorized = Error

type Unavailable = Error

type ListSandboxesParams struct {
	Metadata     *string         `form:"metadata,omitempty" json:"metadata,omitempty"`
	State        *[]SandboxState `form:"state,omitempty" json:"state,omitempty"`
	Template     *string         `form:"template,omitempty" json:"template,omitempty"`
	StartedAfter *string         `form:"startedAfter,omitempty" json:"startedAfter,omitempty"`
	Order        *string         `form:"order,omitempty" json:"order,omitempty"`
	NextToken    *string         `form:"nextToken,omitempty" json:"nextToken,omitempty"`
	Limit        *int            `form:"limit,omitempty" json:"limit,omitempty"`
}

type RefreshSandboxJSONBody struct {
	Duration int32 `json:"duration"`
}

type CreateSandboxJSONRequestBody = NewSandbox

type ConnectSandboxJSONRequestBody = TimeoutOption

type RefreshSandboxJSONRequestBody RefreshSandboxJSONBody

type ResumeSandboxJSONRequestBody = TimeoutOption

type SetSandboxTimeoutJSONRequestBody = TimeoutOption

// RequestEditorFn mutates an outgoing request before it is sent.
type RequestEditorFn func(ctx context.Context, req *http.Request) error

// HttpRequestDoer performs HTTP requests; *http.Client implements it.
type HttpRequestDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Client is a typed HTTP client for the Manager API.
type Client struct {
	// Server is the API base URL; operation paths are appended to it.
	Server string

	// Client sends the requests; defaults to a plain *http.Client.
	Client HttpRequestDoer

	// RequestEditors mutate each request before it is sent.
	RequestEditors []RequestEditorFn
}

// ClientOption customizes a Client at construction.
type ClientOption func(*Client) error

// NewClient builds a Client for server, adding a trailing slash to Server.
func NewClient(server string, opts ...ClientOption) (*Client, error) {
	client := Client{
		Server: server,
	}
	for _, o := range opts {
		if err := o(&client); err != nil {
			return nil, err
		}
	}
	if !strings.HasSuffix(client.Server, "/") {
		client.Server += "/"
	}
	if client.Client == nil {
		client.Client = &http.Client{}
	}
	return &client, nil
}

// WithHTTPClient overrides the default Doer; useful for tests.
func WithHTTPClient(doer HttpRequestDoer) ClientOption {
	return func(c *Client) error {
		c.Client = doer
		return nil
	}
}

// WithRequestEditorFn registers a hook that runs before each request is sent.
func WithRequestEditorFn(fn RequestEditorFn) ClientOption {
	return func(c *Client) error {
		c.RequestEditors = append(c.RequestEditors, fn)
		return nil
	}
}

type ClientInterface interface {

	// ListSandboxes sends GET /sandboxes.
	ListSandboxes(ctx context.Context, params *ListSandboxesParams, reqEditors ...RequestEditorFn) (*http.Response, error)

	// CreateSandboxWithBody sends POST /sandboxes with a caller-supplied content type.
	CreateSandboxWithBody(ctx context.Context, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*http.Response, error)

	// CreateSandbox sends POST /sandboxes with a JSON body.
	CreateSandbox(ctx context.Context, body CreateSandboxJSONRequestBody, reqEditors ...RequestEditorFn) (*http.Response, error)

	// DeleteSandbox sends DELETE /sandboxes/{sandboxID}.
	DeleteSandbox(ctx context.Context, sandboxID SandboxID, reqEditors ...RequestEditorFn) (*http.Response, error)

	// GetSandbox sends GET /sandboxes/{sandboxID}.
	GetSandbox(ctx context.Context, sandboxID SandboxID, reqEditors ...RequestEditorFn) (*http.Response, error)

	// ConnectSandboxWithBody sends POST /sandboxes/{sandboxID}/connect with a caller-supplied content type.
	ConnectSandboxWithBody(ctx context.Context, sandboxID SandboxID, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*http.Response, error)

	// ConnectSandbox sends POST /sandboxes/{sandboxID}/connect with a JSON body.
	ConnectSandbox(ctx context.Context, sandboxID SandboxID, body ConnectSandboxJSONRequestBody, reqEditors ...RequestEditorFn) (*http.Response, error)

	// PauseSandbox sends POST /sandboxes/{sandboxID}/pause.
	PauseSandbox(ctx context.Context, sandboxID SandboxID, reqEditors ...RequestEditorFn) (*http.Response, error)

	// RefreshSandboxWithBody sends POST /sandboxes/{sandboxID}/refreshes with a caller-supplied content type.
	RefreshSandboxWithBody(ctx context.Context, sandboxID SandboxID, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*http.Response, error)

	// RefreshSandbox sends POST /sandboxes/{sandboxID}/refreshes with a JSON body.
	RefreshSandbox(ctx context.Context, sandboxID SandboxID, body RefreshSandboxJSONRequestBody, reqEditors ...RequestEditorFn) (*http.Response, error)

	// ResumeSandboxWithBody sends POST /sandboxes/{sandboxID}/resume with a caller-supplied content type.
	ResumeSandboxWithBody(ctx context.Context, sandboxID SandboxID, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*http.Response, error)

	// ResumeSandbox sends POST /sandboxes/{sandboxID}/resume with a JSON body.
	ResumeSandbox(ctx context.Context, sandboxID SandboxID, body ResumeSandboxJSONRequestBody, reqEditors ...RequestEditorFn) (*http.Response, error)

	// SetSandboxTimeoutWithBody sends POST /sandboxes/{sandboxID}/timeout with a caller-supplied content type.
	SetSandboxTimeoutWithBody(ctx context.Context, sandboxID SandboxID, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*http.Response, error)

	// SetSandboxTimeout sends POST /sandboxes/{sandboxID}/timeout with a JSON body.
	SetSandboxTimeout(ctx context.Context, sandboxID SandboxID, body SetSandboxTimeoutJSONRequestBody, reqEditors ...RequestEditorFn) (*http.Response, error)

	// ListTemplates sends GET /templates.
	ListTemplates(ctx context.Context, reqEditors ...RequestEditorFn) (*http.Response, error)
}

func (c *Client) ListSandboxes(ctx context.Context, params *ListSandboxesParams, reqEditors ...RequestEditorFn) (*http.Response, error) {
	req, err := NewListSandboxesRequest(c.Server, params)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	if err := c.applyEditors(ctx, req, reqEditors); err != nil {
		return nil, err
	}
	return c.Client.Do(req)
}

func (c *Client) CreateSandboxWithBody(ctx context.Context, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*http.Response, error) {
	req, err := NewCreateSandboxRequestWithBody(c.Server, contentType, body)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	if err := c.applyEditors(ctx, req, reqEditors); err != nil {
		return nil, err
	}
	return c.Client.Do(req)
}

func (c *Client) CreateSandbox(ctx context.Context, body CreateSandboxJSONRequestBody, reqEditors ...RequestEditorFn) (*http.Response, error) {
	req, err := NewCreateSandboxRequest(c.Server, body)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	if err := c.applyEditors(ctx, req, reqEditors); err != nil {
		return nil, err
	}
	return c.Client.Do(req)
}

func (c *Client) DeleteSandbox(ctx context.Context, sandboxID SandboxID, reqEditors ...RequestEditorFn) (*http.Response, error) {
	req, err := NewDeleteSandboxRequest(c.Server, sandboxID)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	if err := c.applyEditors(ctx, req, reqEditors); err != nil {
		return nil, err
	}
	return c.Client.Do(req)
}

func (c *Client) GetSandbox(ctx context.Context, sandboxID SandboxID, reqEditors ...RequestEditorFn) (*http.Response, error) {
	req, err := NewGetSandboxRequest(c.Server, sandboxID)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	if err := c.applyEditors(ctx, req, reqEditors); err != nil {
		return nil, err
	}
	return c.Client.Do(req)
}

func (c *Client) ConnectSandboxWithBody(ctx context.Context, sandboxID SandboxID, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*http.Response, error) {
	req, err := NewConnectSandboxRequestWithBody(c.Server, sandboxID, contentType, body)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	if err := c.applyEditors(ctx, req, reqEditors); err != nil {
		return nil, err
	}
	return c.Client.Do(req)
}

func (c *Client) ConnectSandbox(ctx context.Context, sandboxID SandboxID, body ConnectSandboxJSONRequestBody, reqEditors ...RequestEditorFn) (*http.Response, error) {
	req, err := NewConnectSandboxRequest(c.Server, sandboxID, body)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	if err := c.applyEditors(ctx, req, reqEditors); err != nil {
		return nil, err
	}
	return c.Client.Do(req)
}

func (c *Client) PauseSandbox(ctx context.Context, sandboxID SandboxID, reqEditors ...RequestEditorFn) (*http.Response, error) {
	req, err := NewPauseSandboxRequest(c.Server, sandboxID)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	if err := c.applyEditors(ctx, req, reqEditors); err != nil {
		return nil, err
	}
	return c.Client.Do(req)
}

func (c *Client) RefreshSandboxWithBody(ctx context.Context, sandboxID SandboxID, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*http.Response, error) {
	req, err := NewRefreshSandboxRequestWithBody(c.Server, sandboxID, contentType, body)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	if err := c.applyEditors(ctx, req, reqEditors); err != nil {
		return nil, err
	}
	return c.Client.Do(req)
}

func (c *Client) RefreshSandbox(ctx context.Context, sandboxID SandboxID, body RefreshSandboxJSONRequestBody, reqEditors ...RequestEditorFn) (*http.Response, error) {
	req, err := NewRefreshSandboxRequest(c.Server, sandboxID, body)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	if err := c.applyEditors(ctx, req, reqEditors); err != nil {
		return nil, err
	}
	return c.Client.Do(req)
}

func (c *Client) ResumeSandboxWithBody(ctx context.Context, sandboxID SandboxID, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*http.Response, error) {
	req, err := NewResumeSandboxRequestWithBody(c.Server, sandboxID, contentType, body)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	if err := c.applyEditors(ctx, req, reqEditors); err != nil {
		return nil, err
	}
	return c.Client.Do(req)
}

func (c *Client) ResumeSandbox(ctx context.Context, sandboxID SandboxID, body ResumeSandboxJSONRequestBody, reqEditors ...RequestEditorFn) (*http.Response, error) {
	req, err := NewResumeSandboxRequest(c.Server, sandboxID, body)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	if err := c.applyEditors(ctx, req, reqEditors); err != nil {
		return nil, err
	}
	return c.Client.Do(req)
}

func (c *Client) SetSandboxTimeoutWithBody(ctx context.Context, sandboxID SandboxID, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*http.Response, error) {
	req, err := NewSetSandboxTimeoutRequestWithBody(c.Server, sandboxID, contentType, body)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	if err := c.applyEditors(ctx, req, reqEditors); err != nil {
		return nil, err
	}
	return c.Client.Do(req)
}

func (c *Client) SetSandboxTimeout(ctx context.Context, sandboxID SandboxID, body SetSandboxTimeoutJSONRequestBody, reqEditors ...RequestEditorFn) (*http.Response, error) {
	req, err := NewSetSandboxTimeoutRequest(c.Server, sandboxID, body)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	if err := c.applyEditors(ctx, req, reqEditors); err != nil {
		return nil, err
	}
	return c.Client.Do(req)
}

func (c *Client) ListTemplates(ctx context.Context, reqEditors ...RequestEditorFn) (*http.Response, error) {
	req, err := NewListTemplatesRequest(c.Server)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	if err := c.applyEditors(ctx, req, reqEditors); err != nil {
		return nil, err
	}
	return c.Client.Do(req)
}

// newOperationRequest builds a request for a path relative to server; "/" paths get a "." prefix.
func newOperationRequest(server, method, operationPath string, body io.Reader) (*http.Request, error) {
	serverURL, err := url.Parse(server)
	if err != nil {
		return nil, err
	}
	if operationPath[0] == '/' {
		operationPath = "." + operationPath
	}
	queryURL, err := serverURL.Parse(operationPath)
	if err != nil {
		return nil, err
	}
	return http.NewRequest(method, queryURL.String(), body)
}

func NewListSandboxesRequest(server string, params *ListSandboxesParams) (*http.Request, error) {
	req, err := newOperationRequest(server, http.MethodGet, "/sandboxes", nil)
	if err != nil {
		return nil, err
	}

	if params != nil {
		queryValues := req.URL.Query()
		// rawQueryFragments holds pre-encoded styled params so literal commas stay delimiters.
		var rawQueryFragments []string

		for _, qp := range []struct {
			name    string
			value   any
			typ     string
			explode bool
		}{
			{"metadata", params.Metadata, "string", true},
			{"state", params.State, "array", false},
			{"template", params.Template, "string", true},
			{"startedAfter", params.StartedAfter, "string", true},
			{"order", params.Order, "string", true},
			{"nextToken", params.NextToken, "string", true},
			{"limit", params.Limit, "integer", true},
		} {
			// A typed nil pointer in an interface is != nil; check Kind/IsNil.
			if v := reflect.ValueOf(qp.value); v.Kind() == reflect.Pointer && v.IsNil() {
				continue
			}
			queryFrag, err := runtime.StyleParamWithOptions("form", qp.explode, qp.name, qp.value, runtime.StyleParamOptions{ParamLocation: runtime.ParamLocationQuery, Type: qp.typ, Format: ""})
			if err != nil {
				return nil, err
			}
			rawQueryFragments = append(rawQueryFragments, strings.Split(queryFrag, "&")...)
		}

		if encoded := queryValues.Encode(); encoded != "" {
			rawQueryFragments = append(rawQueryFragments, encoded)
		}
		req.URL.RawQuery = strings.Join(rawQueryFragments, "&")
	}

	return req, nil
}

func NewCreateSandboxRequest(server string, body CreateSandboxJSONRequestBody) (*http.Request, error) {
	var bodyReader io.Reader
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	bodyReader = bytes.NewReader(buf)
	return NewCreateSandboxRequestWithBody(server, "application/json", bodyReader)
}

func NewCreateSandboxRequestWithBody(server string, contentType string, body io.Reader) (*http.Request, error) {
	var err error

	req, err := newOperationRequest(server, http.MethodPost, "/sandboxes", body)
	if err != nil {
		return nil, err
	}

	req.Header.Add("Content-Type", contentType)

	return req, nil
}

func NewDeleteSandboxRequest(server string, sandboxID SandboxID) (*http.Request, error) {
	var err error

	var pathParam0 string

	pathParam0, err = runtime.StyleParamWithOptions("simple", false, "sandboxID", sandboxID, runtime.StyleParamOptions{ParamLocation: runtime.ParamLocationPath, Type: "string", Format: ""})
	if err != nil {
		return nil, err
	}

	req, err := newOperationRequest(server, http.MethodDelete, fmt.Sprintf("/sandboxes/%s", pathParam0), nil)
	if err != nil {
		return nil, err
	}

	return req, nil
}

func NewGetSandboxRequest(server string, sandboxID SandboxID) (*http.Request, error) {
	var err error

	var pathParam0 string

	pathParam0, err = runtime.StyleParamWithOptions("simple", false, "sandboxID", sandboxID, runtime.StyleParamOptions{ParamLocation: runtime.ParamLocationPath, Type: "string", Format: ""})
	if err != nil {
		return nil, err
	}

	req, err := newOperationRequest(server, http.MethodGet, fmt.Sprintf("/sandboxes/%s", pathParam0), nil)
	if err != nil {
		return nil, err
	}

	return req, nil
}

func NewConnectSandboxRequest(server string, sandboxID SandboxID, body ConnectSandboxJSONRequestBody) (*http.Request, error) {
	var bodyReader io.Reader
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	bodyReader = bytes.NewReader(buf)
	return NewConnectSandboxRequestWithBody(server, sandboxID, "application/json", bodyReader)
}

func NewConnectSandboxRequestWithBody(server string, sandboxID SandboxID, contentType string, body io.Reader) (*http.Request, error) {
	var err error

	var pathParam0 string

	pathParam0, err = runtime.StyleParamWithOptions("simple", false, "sandboxID", sandboxID, runtime.StyleParamOptions{ParamLocation: runtime.ParamLocationPath, Type: "string", Format: ""})
	if err != nil {
		return nil, err
	}

	req, err := newOperationRequest(server, http.MethodPost, fmt.Sprintf("/sandboxes/%s/connect", pathParam0), body)
	if err != nil {
		return nil, err
	}

	req.Header.Add("Content-Type", contentType)

	return req, nil
}

func NewPauseSandboxRequest(server string, sandboxID SandboxID) (*http.Request, error) {
	var err error

	var pathParam0 string

	pathParam0, err = runtime.StyleParamWithOptions("simple", false, "sandboxID", sandboxID, runtime.StyleParamOptions{ParamLocation: runtime.ParamLocationPath, Type: "string", Format: ""})
	if err != nil {
		return nil, err
	}

	req, err := newOperationRequest(server, http.MethodPost, fmt.Sprintf("/sandboxes/%s/pause", pathParam0), nil)
	if err != nil {
		return nil, err
	}

	return req, nil
}

func NewRefreshSandboxRequest(server string, sandboxID SandboxID, body RefreshSandboxJSONRequestBody) (*http.Request, error) {
	var bodyReader io.Reader
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	bodyReader = bytes.NewReader(buf)
	return NewRefreshSandboxRequestWithBody(server, sandboxID, "application/json", bodyReader)
}

func NewRefreshSandboxRequestWithBody(server string, sandboxID SandboxID, contentType string, body io.Reader) (*http.Request, error) {
	var err error

	var pathParam0 string

	pathParam0, err = runtime.StyleParamWithOptions("simple", false, "sandboxID", sandboxID, runtime.StyleParamOptions{ParamLocation: runtime.ParamLocationPath, Type: "string", Format: ""})
	if err != nil {
		return nil, err
	}

	req, err := newOperationRequest(server, http.MethodPost, fmt.Sprintf("/sandboxes/%s/refreshes", pathParam0), body)
	if err != nil {
		return nil, err
	}

	req.Header.Add("Content-Type", contentType)

	return req, nil
}

func NewResumeSandboxRequest(server string, sandboxID SandboxID, body ResumeSandboxJSONRequestBody) (*http.Request, error) {
	var bodyReader io.Reader
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	bodyReader = bytes.NewReader(buf)
	return NewResumeSandboxRequestWithBody(server, sandboxID, "application/json", bodyReader)
}

func NewResumeSandboxRequestWithBody(server string, sandboxID SandboxID, contentType string, body io.Reader) (*http.Request, error) {
	var err error

	var pathParam0 string

	pathParam0, err = runtime.StyleParamWithOptions("simple", false, "sandboxID", sandboxID, runtime.StyleParamOptions{ParamLocation: runtime.ParamLocationPath, Type: "string", Format: ""})
	if err != nil {
		return nil, err
	}

	req, err := newOperationRequest(server, http.MethodPost, fmt.Sprintf("/sandboxes/%s/resume", pathParam0), body)
	if err != nil {
		return nil, err
	}

	req.Header.Add("Content-Type", contentType)

	return req, nil
}

func NewSetSandboxTimeoutRequest(server string, sandboxID SandboxID, body SetSandboxTimeoutJSONRequestBody) (*http.Request, error) {
	var bodyReader io.Reader
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	bodyReader = bytes.NewReader(buf)
	return NewSetSandboxTimeoutRequestWithBody(server, sandboxID, "application/json", bodyReader)
}

func NewSetSandboxTimeoutRequestWithBody(server string, sandboxID SandboxID, contentType string, body io.Reader) (*http.Request, error) {
	var err error

	var pathParam0 string

	pathParam0, err = runtime.StyleParamWithOptions("simple", false, "sandboxID", sandboxID, runtime.StyleParamOptions{ParamLocation: runtime.ParamLocationPath, Type: "string", Format: ""})
	if err != nil {
		return nil, err
	}

	req, err := newOperationRequest(server, http.MethodPost, fmt.Sprintf("/sandboxes/%s/timeout", pathParam0), body)
	if err != nil {
		return nil, err
	}

	req.Header.Add("Content-Type", contentType)

	return req, nil
}

func NewListTemplatesRequest(server string) (*http.Request, error) {
	var err error

	req, err := newOperationRequest(server, http.MethodGet, "/templates", nil)
	if err != nil {
		return nil, err
	}

	return req, nil
}

func (c *Client) applyEditors(ctx context.Context, req *http.Request, additionalEditors []RequestEditorFn) error {
	for _, r := range c.RequestEditors {
		if err := r(ctx, req); err != nil {
			return err
		}
	}
	for _, r := range additionalEditors {
		if err := r(ctx, req); err != nil {
			return err
		}
	}
	return nil
}

// ClientWithResponses parses responses into typed wrappers.
type ClientWithResponses struct {
	ClientInterface
}

func NewClientWithResponses(server string, opts ...ClientOption) (*ClientWithResponses, error) {
	client, err := NewClient(server, opts...)
	if err != nil {
		return nil, err
	}
	return &ClientWithResponses{client}, nil
}

type ClientWithResponsesInterface interface {

	// ListSandboxesWithResponse sends GET /sandboxes and parses the typed response.
	ListSandboxesWithResponse(ctx context.Context, params *ListSandboxesParams, reqEditors ...RequestEditorFn) (*ListSandboxesResponse, error)

	// CreateSandboxWithBodyWithResponse sends POST /sandboxes with a caller-supplied content type and parses the response.
	CreateSandboxWithBodyWithResponse(ctx context.Context, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*CreateSandboxResponse, error)

	// CreateSandboxWithResponse sends POST /sandboxes with a JSON body and parses the typed response.
	CreateSandboxWithResponse(ctx context.Context, body CreateSandboxJSONRequestBody, reqEditors ...RequestEditorFn) (*CreateSandboxResponse, error)

	// DeleteSandboxWithResponse sends DELETE /sandboxes/{sandboxID} and parses the typed response.
	DeleteSandboxWithResponse(ctx context.Context, sandboxID SandboxID, reqEditors ...RequestEditorFn) (*DeleteSandboxResponse, error)

	// GetSandboxWithResponse sends GET /sandboxes/{sandboxID} and parses the typed response.
	GetSandboxWithResponse(ctx context.Context, sandboxID SandboxID, reqEditors ...RequestEditorFn) (*GetSandboxResponse, error)

	// ConnectSandboxWithBodyWithResponse sends POST /sandboxes/{sandboxID}/connect with a caller-supplied content type and parses the response.
	ConnectSandboxWithBodyWithResponse(ctx context.Context, sandboxID SandboxID, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*ConnectSandboxResponse, error)

	// ConnectSandboxWithResponse sends POST /sandboxes/{sandboxID}/connect with a JSON body and parses the typed response.
	ConnectSandboxWithResponse(ctx context.Context, sandboxID SandboxID, body ConnectSandboxJSONRequestBody, reqEditors ...RequestEditorFn) (*ConnectSandboxResponse, error)

	// PauseSandboxWithResponse sends POST /sandboxes/{sandboxID}/pause and parses the typed response.
	PauseSandboxWithResponse(ctx context.Context, sandboxID SandboxID, reqEditors ...RequestEditorFn) (*PauseSandboxResponse, error)

	// RefreshSandboxWithBodyWithResponse sends POST /sandboxes/{sandboxID}/refreshes with a caller-supplied content type and parses the response.
	RefreshSandboxWithBodyWithResponse(ctx context.Context, sandboxID SandboxID, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*RefreshSandboxResponse, error)

	// RefreshSandboxWithResponse sends POST /sandboxes/{sandboxID}/refreshes with a JSON body and parses the typed response.
	RefreshSandboxWithResponse(ctx context.Context, sandboxID SandboxID, body RefreshSandboxJSONRequestBody, reqEditors ...RequestEditorFn) (*RefreshSandboxResponse, error)

	// ResumeSandboxWithBodyWithResponse sends POST /sandboxes/{sandboxID}/resume with a caller-supplied content type and parses the response.
	ResumeSandboxWithBodyWithResponse(ctx context.Context, sandboxID SandboxID, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*ResumeSandboxResponse, error)

	// ResumeSandboxWithResponse sends POST /sandboxes/{sandboxID}/resume with a JSON body and parses the typed response.
	ResumeSandboxWithResponse(ctx context.Context, sandboxID SandboxID, body ResumeSandboxJSONRequestBody, reqEditors ...RequestEditorFn) (*ResumeSandboxResponse, error)

	// SetSandboxTimeoutWithBodyWithResponse sends POST /sandboxes/{sandboxID}/timeout with a caller-supplied content type and parses the response.
	SetSandboxTimeoutWithBodyWithResponse(ctx context.Context, sandboxID SandboxID, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*SetSandboxTimeoutResponse, error)

	// SetSandboxTimeoutWithResponse sends POST /sandboxes/{sandboxID}/timeout with a JSON body and parses the typed response.
	SetSandboxTimeoutWithResponse(ctx context.Context, sandboxID SandboxID, body SetSandboxTimeoutJSONRequestBody, reqEditors ...RequestEditorFn) (*SetSandboxTimeoutResponse, error)

	// ListTemplatesWithResponse sends GET /templates and parses the typed response.
	ListTemplatesWithResponse(ctx context.Context, reqEditors ...RequestEditorFn) (*ListTemplatesResponse, error)
}

// ListSandboxesResponse200Headers are the declared headers of a ListSandboxes 200 response.
type ListSandboxesResponse200Headers struct {
	XNextToken    *string
	XTotalRunning *int
}

type ListSandboxesResponse struct {
	Body         []byte
	HTTPResponse *http.Response
	JSON200      *[]Sandbox
	JSON400      *BadRequest
	JSON401      *Unauthorized
	Headers200   *ListSandboxesResponse200Headers
}

func (r ListSandboxesResponse) GetJSON200() *[]Sandbox {
	return r.JSON200
}

func (r ListSandboxesResponse) GetJSON400() *BadRequest {
	return r.JSON400
}

func (r ListSandboxesResponse) GetJSON401() *Unauthorized {
	return r.JSON401
}

func (r ListSandboxesResponse) GetBody() []byte {
	return r.Body
}

func (r ListSandboxesResponse) Status() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Status
	}
	return http.StatusText(0)
}

func (r ListSandboxesResponse) StatusCode() int {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.StatusCode
	}
	return 0
}

func (r ListSandboxesResponse) ContentType() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Header.Get("Content-Type")
	}
	return ""
}

type CreateSandboxResponse struct {
	Body         []byte
	HTTPResponse *http.Response
	JSON201      *Sandbox
	JSON400      *BadRequest
	JSON401      *Unauthorized
	JSON404      *NotFound
	JSON429      *RateLimited
	JSON503      *Unavailable
}

func (r CreateSandboxResponse) GetJSON201() *Sandbox {
	return r.JSON201
}

func (r CreateSandboxResponse) GetJSON400() *BadRequest {
	return r.JSON400
}

func (r CreateSandboxResponse) GetJSON401() *Unauthorized {
	return r.JSON401
}

func (r CreateSandboxResponse) GetJSON404() *NotFound {
	return r.JSON404
}

func (r CreateSandboxResponse) GetJSON429() *RateLimited {
	return r.JSON429
}

func (r CreateSandboxResponse) GetJSON503() *Unavailable {
	return r.JSON503
}

func (r CreateSandboxResponse) GetBody() []byte {
	return r.Body
}

func (r CreateSandboxResponse) Status() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Status
	}
	return http.StatusText(0)
}

func (r CreateSandboxResponse) StatusCode() int {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.StatusCode
	}
	return 0
}

func (r CreateSandboxResponse) ContentType() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Header.Get("Content-Type")
	}
	return ""
}

type DeleteSandboxResponse struct {
	Body         []byte
	HTTPResponse *http.Response
	JSON404      *NotFound
}

func (r DeleteSandboxResponse) GetJSON404() *NotFound {
	return r.JSON404
}

func (r DeleteSandboxResponse) GetBody() []byte {
	return r.Body
}

func (r DeleteSandboxResponse) Status() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Status
	}
	return http.StatusText(0)
}

func (r DeleteSandboxResponse) StatusCode() int {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.StatusCode
	}
	return 0
}

func (r DeleteSandboxResponse) ContentType() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Header.Get("Content-Type")
	}
	return ""
}

type GetSandboxResponse struct {
	Body         []byte
	HTTPResponse *http.Response
	JSON200      *Sandbox
	JSON404      *NotFound
}

func (r GetSandboxResponse) GetJSON200() *Sandbox {
	return r.JSON200
}

func (r GetSandboxResponse) GetJSON404() *NotFound {
	return r.JSON404
}

func (r GetSandboxResponse) GetBody() []byte {
	return r.Body
}

func (r GetSandboxResponse) Status() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Status
	}
	return http.StatusText(0)
}

func (r GetSandboxResponse) StatusCode() int {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.StatusCode
	}
	return 0
}

func (r GetSandboxResponse) ContentType() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Header.Get("Content-Type")
	}
	return ""
}

type ConnectSandboxResponse struct {
	Body         []byte
	HTTPResponse *http.Response
	JSON200      *Sandbox
	JSON201      *Sandbox
	JSON404      *NotFound
	JSON409      *Conflict
}

func (r ConnectSandboxResponse) GetJSON200() *Sandbox {
	return r.JSON200
}

func (r ConnectSandboxResponse) GetJSON201() *Sandbox {
	return r.JSON201
}

func (r ConnectSandboxResponse) GetJSON404() *NotFound {
	return r.JSON404
}

func (r ConnectSandboxResponse) GetJSON409() *Conflict {
	return r.JSON409
}

func (r ConnectSandboxResponse) GetBody() []byte {
	return r.Body
}

func (r ConnectSandboxResponse) Status() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Status
	}
	return http.StatusText(0)
}

func (r ConnectSandboxResponse) StatusCode() int {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.StatusCode
	}
	return 0
}

func (r ConnectSandboxResponse) ContentType() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Header.Get("Content-Type")
	}
	return ""
}

type PauseSandboxResponse struct {
	Body         []byte
	HTTPResponse *http.Response
	JSON404      *NotFound
	JSON409      *Conflict
}

func (r PauseSandboxResponse) GetJSON404() *NotFound {
	return r.JSON404
}

func (r PauseSandboxResponse) GetJSON409() *Conflict {
	return r.JSON409
}

func (r PauseSandboxResponse) GetBody() []byte {
	return r.Body
}

func (r PauseSandboxResponse) Status() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Status
	}
	return http.StatusText(0)
}

func (r PauseSandboxResponse) StatusCode() int {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.StatusCode
	}
	return 0
}

func (r PauseSandboxResponse) ContentType() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Header.Get("Content-Type")
	}
	return ""
}

type RefreshSandboxResponse struct {
	Body         []byte
	HTTPResponse *http.Response
	JSON400      *BadRequest
	JSON404      *NotFound
}

func (r RefreshSandboxResponse) GetJSON400() *BadRequest {
	return r.JSON400
}

func (r RefreshSandboxResponse) GetJSON404() *NotFound {
	return r.JSON404
}

func (r RefreshSandboxResponse) GetBody() []byte {
	return r.Body
}

func (r RefreshSandboxResponse) Status() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Status
	}
	return http.StatusText(0)
}

func (r RefreshSandboxResponse) StatusCode() int {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.StatusCode
	}
	return 0
}

func (r RefreshSandboxResponse) ContentType() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Header.Get("Content-Type")
	}
	return ""
}

type ResumeSandboxResponse struct {
	Body         []byte
	HTTPResponse *http.Response
	JSON201      *Sandbox
	JSON404      *NotFound
	JSON409      *Conflict
}

func (r ResumeSandboxResponse) GetJSON201() *Sandbox {
	return r.JSON201
}

func (r ResumeSandboxResponse) GetJSON404() *NotFound {
	return r.JSON404
}

func (r ResumeSandboxResponse) GetJSON409() *Conflict {
	return r.JSON409
}

func (r ResumeSandboxResponse) GetBody() []byte {
	return r.Body
}

func (r ResumeSandboxResponse) Status() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Status
	}
	return http.StatusText(0)
}

func (r ResumeSandboxResponse) StatusCode() int {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.StatusCode
	}
	return 0
}

func (r ResumeSandboxResponse) ContentType() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Header.Get("Content-Type")
	}
	return ""
}

type SetSandboxTimeoutResponse struct {
	Body         []byte
	HTTPResponse *http.Response
	JSON400      *BadRequest
	JSON404      *NotFound
}

func (r SetSandboxTimeoutResponse) GetJSON400() *BadRequest {
	return r.JSON400
}

func (r SetSandboxTimeoutResponse) GetJSON404() *NotFound {
	return r.JSON404
}

func (r SetSandboxTimeoutResponse) GetBody() []byte {
	return r.Body
}

func (r SetSandboxTimeoutResponse) Status() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Status
	}
	return http.StatusText(0)
}

func (r SetSandboxTimeoutResponse) StatusCode() int {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.StatusCode
	}
	return 0
}

func (r SetSandboxTimeoutResponse) ContentType() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Header.Get("Content-Type")
	}
	return ""
}

type ListTemplatesResponse struct {
	Body         []byte
	HTTPResponse *http.Response
	JSON200      *[]Template
	JSON401      *Unauthorized
	JSON403      *Forbidden
}

func (r ListTemplatesResponse) GetJSON200() *[]Template {
	return r.JSON200
}

func (r ListTemplatesResponse) GetJSON401() *Unauthorized {
	return r.JSON401
}

func (r ListTemplatesResponse) GetJSON403() *Forbidden {
	return r.JSON403
}

func (r ListTemplatesResponse) GetBody() []byte {
	return r.Body
}

func (r ListTemplatesResponse) Status() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Status
	}
	return http.StatusText(0)
}

func (r ListTemplatesResponse) StatusCode() int {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.StatusCode
	}
	return 0
}

func (r ListTemplatesResponse) ContentType() string {
	if r.HTTPResponse != nil {
		return r.HTTPResponse.Header.Get("Content-Type")
	}
	return ""
}

func (c *ClientWithResponses) ListSandboxesWithResponse(ctx context.Context, params *ListSandboxesParams, reqEditors ...RequestEditorFn) (*ListSandboxesResponse, error) {
	rsp, err := c.ListSandboxes(ctx, params, reqEditors...)
	if err != nil {
		return nil, err
	}
	return ParseListSandboxesResponse(rsp)
}

func (c *ClientWithResponses) CreateSandboxWithBodyWithResponse(ctx context.Context, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*CreateSandboxResponse, error) {
	rsp, err := c.CreateSandboxWithBody(ctx, contentType, body, reqEditors...)
	if err != nil {
		return nil, err
	}
	return ParseCreateSandboxResponse(rsp)
}

func (c *ClientWithResponses) CreateSandboxWithResponse(ctx context.Context, body CreateSandboxJSONRequestBody, reqEditors ...RequestEditorFn) (*CreateSandboxResponse, error) {
	rsp, err := c.CreateSandbox(ctx, body, reqEditors...)
	if err != nil {
		return nil, err
	}
	return ParseCreateSandboxResponse(rsp)
}

func (c *ClientWithResponses) DeleteSandboxWithResponse(ctx context.Context, sandboxID SandboxID, reqEditors ...RequestEditorFn) (*DeleteSandboxResponse, error) {
	rsp, err := c.DeleteSandbox(ctx, sandboxID, reqEditors...)
	if err != nil {
		return nil, err
	}
	return ParseDeleteSandboxResponse(rsp)
}

func (c *ClientWithResponses) GetSandboxWithResponse(ctx context.Context, sandboxID SandboxID, reqEditors ...RequestEditorFn) (*GetSandboxResponse, error) {
	rsp, err := c.GetSandbox(ctx, sandboxID, reqEditors...)
	if err != nil {
		return nil, err
	}
	return ParseGetSandboxResponse(rsp)
}

func (c *ClientWithResponses) ConnectSandboxWithBodyWithResponse(ctx context.Context, sandboxID SandboxID, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*ConnectSandboxResponse, error) {
	rsp, err := c.ConnectSandboxWithBody(ctx, sandboxID, contentType, body, reqEditors...)
	if err != nil {
		return nil, err
	}
	return ParseConnectSandboxResponse(rsp)
}

func (c *ClientWithResponses) ConnectSandboxWithResponse(ctx context.Context, sandboxID SandboxID, body ConnectSandboxJSONRequestBody, reqEditors ...RequestEditorFn) (*ConnectSandboxResponse, error) {
	rsp, err := c.ConnectSandbox(ctx, sandboxID, body, reqEditors...)
	if err != nil {
		return nil, err
	}
	return ParseConnectSandboxResponse(rsp)
}

func (c *ClientWithResponses) PauseSandboxWithResponse(ctx context.Context, sandboxID SandboxID, reqEditors ...RequestEditorFn) (*PauseSandboxResponse, error) {
	rsp, err := c.PauseSandbox(ctx, sandboxID, reqEditors...)
	if err != nil {
		return nil, err
	}
	return ParsePauseSandboxResponse(rsp)
}

func (c *ClientWithResponses) RefreshSandboxWithBodyWithResponse(ctx context.Context, sandboxID SandboxID, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*RefreshSandboxResponse, error) {
	rsp, err := c.RefreshSandboxWithBody(ctx, sandboxID, contentType, body, reqEditors...)
	if err != nil {
		return nil, err
	}
	return ParseRefreshSandboxResponse(rsp)
}

func (c *ClientWithResponses) RefreshSandboxWithResponse(ctx context.Context, sandboxID SandboxID, body RefreshSandboxJSONRequestBody, reqEditors ...RequestEditorFn) (*RefreshSandboxResponse, error) {
	rsp, err := c.RefreshSandbox(ctx, sandboxID, body, reqEditors...)
	if err != nil {
		return nil, err
	}
	return ParseRefreshSandboxResponse(rsp)
}

func (c *ClientWithResponses) ResumeSandboxWithBodyWithResponse(ctx context.Context, sandboxID SandboxID, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*ResumeSandboxResponse, error) {
	rsp, err := c.ResumeSandboxWithBody(ctx, sandboxID, contentType, body, reqEditors...)
	if err != nil {
		return nil, err
	}
	return ParseResumeSandboxResponse(rsp)
}

func (c *ClientWithResponses) ResumeSandboxWithResponse(ctx context.Context, sandboxID SandboxID, body ResumeSandboxJSONRequestBody, reqEditors ...RequestEditorFn) (*ResumeSandboxResponse, error) {
	rsp, err := c.ResumeSandbox(ctx, sandboxID, body, reqEditors...)
	if err != nil {
		return nil, err
	}
	return ParseResumeSandboxResponse(rsp)
}

func (c *ClientWithResponses) SetSandboxTimeoutWithBodyWithResponse(ctx context.Context, sandboxID SandboxID, contentType string, body io.Reader, reqEditors ...RequestEditorFn) (*SetSandboxTimeoutResponse, error) {
	rsp, err := c.SetSandboxTimeoutWithBody(ctx, sandboxID, contentType, body, reqEditors...)
	if err != nil {
		return nil, err
	}
	return ParseSetSandboxTimeoutResponse(rsp)
}

func (c *ClientWithResponses) SetSandboxTimeoutWithResponse(ctx context.Context, sandboxID SandboxID, body SetSandboxTimeoutJSONRequestBody, reqEditors ...RequestEditorFn) (*SetSandboxTimeoutResponse, error) {
	rsp, err := c.SetSandboxTimeout(ctx, sandboxID, body, reqEditors...)
	if err != nil {
		return nil, err
	}
	return ParseSetSandboxTimeoutResponse(rsp)
}

func (c *ClientWithResponses) ListTemplatesWithResponse(ctx context.Context, reqEditors ...RequestEditorFn) (*ListTemplatesResponse, error) {
	rsp, err := c.ListTemplates(ctx, reqEditors...)
	if err != nil {
		return nil, err
	}
	return ParseListTemplatesResponse(rsp)
}

func readResponseBody(rsp *http.Response) ([]byte, error) {
	defer func() { _ = rsp.Body.Close() }()
	return io.ReadAll(rsp.Body)
}

func decodeJSON[T any](bodyBytes []byte) (*T, error) {
	var dest T
	if err := json.Unmarshal(bodyBytes, &dest); err != nil {
		return nil, err
	}
	return &dest, nil
}

func ParseListSandboxesResponse(rsp *http.Response) (*ListSandboxesResponse, error) {
	bodyBytes, err := readResponseBody(rsp)

	response := &ListSandboxesResponse{
		Body:         bodyBytes,
		HTTPResponse: rsp,
	}

	switch {
	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 200:
		response.JSON200, err = decodeJSON[[]Sandbox](bodyBytes)

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 400:
		response.JSON400, err = decodeJSON[BadRequest](bodyBytes)
		if err != nil {
			return nil, err
		}

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 401:
		response.JSON401, err = decodeJSON[Unauthorized](bodyBytes)
		if err != nil {
			return nil, err
		}

	}

	switch {
	case rsp.StatusCode == 200:
		var headers ListSandboxesResponse200Headers
		if values := rsp.Header.Values("X-Next-Token"); len(values) > 0 {
			var value string
			if err := runtime.BindStyledParameterWithOptions("simple", "X-Next-Token", values[0], &value, runtime.BindStyledParameterOptions{ParamLocation: runtime.ParamLocationHeader, Explode: false, Required: false, Type: "string", Format: ""}); err != nil {
				return nil, err
			}
			headers.XNextToken = &value
		}
		if values := rsp.Header.Values("X-Total-Running"); len(values) > 0 {
			var value int
			if err := runtime.BindStyledParameterWithOptions("simple", "X-Total-Running", values[0], &value, runtime.BindStyledParameterOptions{ParamLocation: runtime.ParamLocationHeader, Explode: false, Required: false, Type: "integer", Format: ""}); err != nil {
				return nil, err
			}
			headers.XTotalRunning = &value
		}
		response.Headers200 = &headers
	}

	return response, nil
}

func ParseCreateSandboxResponse(rsp *http.Response) (*CreateSandboxResponse, error) {
	bodyBytes, err := readResponseBody(rsp)

	response := &CreateSandboxResponse{
		Body:         bodyBytes,
		HTTPResponse: rsp,
	}

	switch {
	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 201:
		response.JSON201, err = decodeJSON[Sandbox](bodyBytes)
		if err != nil {
			return nil, err
		}

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 400:
		response.JSON400, err = decodeJSON[BadRequest](bodyBytes)
		if err != nil {
			return nil, err
		}

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 401:
		response.JSON401, err = decodeJSON[Unauthorized](bodyBytes)
		if err != nil {
			return nil, err
		}

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 404:
		response.JSON404, err = decodeJSON[NotFound](bodyBytes)
		if err != nil {
			return nil, err
		}

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 429:
		response.JSON429, err = decodeJSON[RateLimited](bodyBytes)
		if err != nil {
			return nil, err
		}

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 503:
		response.JSON503, err = decodeJSON[Unavailable](bodyBytes)
		if err != nil {
			return nil, err
		}

	}

	return response, nil
}

func ParseDeleteSandboxResponse(rsp *http.Response) (*DeleteSandboxResponse, error) {
	bodyBytes, err := readResponseBody(rsp)

	response := &DeleteSandboxResponse{
		Body:         bodyBytes,
		HTTPResponse: rsp,
	}

	switch {
	case rsp.StatusCode == 204:
		break // No content-type

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 404:
		response.JSON404, err = decodeJSON[NotFound](bodyBytes)
		if err != nil {
			return nil, err
		}

	}

	return response, nil
}

func ParseGetSandboxResponse(rsp *http.Response) (*GetSandboxResponse, error) {
	bodyBytes, err := readResponseBody(rsp)

	response := &GetSandboxResponse{
		Body:         bodyBytes,
		HTTPResponse: rsp,
	}

	switch {
	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 200:
		response.JSON200, err = decodeJSON[Sandbox](bodyBytes)
		if err != nil {
			return nil, err
		}

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 404:
		response.JSON404, err = decodeJSON[NotFound](bodyBytes)
		if err != nil {
			return nil, err
		}

	}

	return response, nil
}

func ParseConnectSandboxResponse(rsp *http.Response) (*ConnectSandboxResponse, error) {
	bodyBytes, err := readResponseBody(rsp)

	response := &ConnectSandboxResponse{
		Body:         bodyBytes,
		HTTPResponse: rsp,
	}

	switch {
	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 200:
		response.JSON200, err = decodeJSON[Sandbox](bodyBytes)
		if err != nil {
			return nil, err
		}

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 201:
		response.JSON201, err = decodeJSON[Sandbox](bodyBytes)
		if err != nil {
			return nil, err
		}

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 404:
		response.JSON404, err = decodeJSON[NotFound](bodyBytes)
		if err != nil {
			return nil, err
		}

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 409:
		response.JSON409, err = decodeJSON[Conflict](bodyBytes)
		if err != nil {
			return nil, err
		}

	}

	return response, nil
}

func ParsePauseSandboxResponse(rsp *http.Response) (*PauseSandboxResponse, error) {
	bodyBytes, err := readResponseBody(rsp)

	response := &PauseSandboxResponse{
		Body:         bodyBytes,
		HTTPResponse: rsp,
	}

	switch {
	case rsp.StatusCode == 204:
		break // No content-type

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 404:
		response.JSON404, err = decodeJSON[NotFound](bodyBytes)
		if err != nil {
			return nil, err
		}

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 409:
		response.JSON409, err = decodeJSON[Conflict](bodyBytes)
		if err != nil {
			return nil, err
		}

	}

	return response, nil
}

func ParseRefreshSandboxResponse(rsp *http.Response) (*RefreshSandboxResponse, error) {
	bodyBytes, err := readResponseBody(rsp)

	response := &RefreshSandboxResponse{
		Body:         bodyBytes,
		HTTPResponse: rsp,
	}

	switch {
	case rsp.StatusCode == 204:
		break // No content-type

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 400:
		response.JSON400, err = decodeJSON[BadRequest](bodyBytes)
		if err != nil {
			return nil, err
		}

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 404:
		response.JSON404, err = decodeJSON[NotFound](bodyBytes)
		if err != nil {
			return nil, err
		}

	}

	return response, nil
}

func ParseResumeSandboxResponse(rsp *http.Response) (*ResumeSandboxResponse, error) {
	bodyBytes, err := readResponseBody(rsp)

	response := &ResumeSandboxResponse{
		Body:         bodyBytes,
		HTTPResponse: rsp,
	}

	switch {
	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 201:
		response.JSON201, err = decodeJSON[Sandbox](bodyBytes)
		if err != nil {
			return nil, err
		}

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 404:
		response.JSON404, err = decodeJSON[NotFound](bodyBytes)
		if err != nil {
			return nil, err
		}

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 409:
		response.JSON409, err = decodeJSON[Conflict](bodyBytes)
		if err != nil {
			return nil, err
		}

	}

	return response, nil
}

func ParseSetSandboxTimeoutResponse(rsp *http.Response) (*SetSandboxTimeoutResponse, error) {
	bodyBytes, err := readResponseBody(rsp)

	response := &SetSandboxTimeoutResponse{
		Body:         bodyBytes,
		HTTPResponse: rsp,
	}

	switch {
	case rsp.StatusCode == 204:
		break // No content-type

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 400:
		response.JSON400, err = decodeJSON[BadRequest](bodyBytes)
		if err != nil {
			return nil, err
		}

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 404:
		response.JSON404, err = decodeJSON[NotFound](bodyBytes)
		if err != nil {
			return nil, err
		}

	}

	return response, nil
}

func ParseListTemplatesResponse(rsp *http.Response) (*ListTemplatesResponse, error) {
	bodyBytes, err := readResponseBody(rsp)

	response := &ListTemplatesResponse{
		Body:         bodyBytes,
		HTTPResponse: rsp,
	}

	switch {
	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 200:
		response.JSON200, err = decodeJSON[[]Template](bodyBytes)

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 401:
		response.JSON401, err = decodeJSON[Unauthorized](bodyBytes)
		if err != nil {
			return nil, err
		}

	case strings.Contains(rsp.Header.Get("Content-Type"), "json") && rsp.StatusCode == 403:
		response.JSON403, err = decodeJSON[Forbidden](bodyBytes)
		if err != nil {
			return nil, err
		}

	}

	return response, nil
}
