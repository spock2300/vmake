package yaegibase

import (
	"context"
	"io"
	"io/fs"
	"net/url"
	"reflect"
	"strings"
	"time"
)

type inspectionHeader map[string][]string

func (h inspectionHeader) Get(key string) string {
	if h == nil {
		return ""
	}
	if values := h[key]; len(values) > 0 {
		return values[0]
	}
	return ""
}

func (h inspectionHeader) Values(key string) []string {
	if h == nil {
		return nil
	}
	return append([]string(nil), h[key]...)
}

func (h inspectionHeader) Set(key, value string) {
	if h != nil {
		h[key] = []string{value}
	}
}

func (h inspectionHeader) Add(key, value string) {
	if h != nil {
		h[key] = append(h[key], value)
	}
}

func (h inspectionHeader) Del(key string) {
	if h != nil {
		delete(h, key)
	}
}

func (h inspectionHeader) Clone() inspectionHeader {
	out := make(inspectionHeader, len(h))
	for key, values := range h {
		out[key] = append([]string(nil), values...)
	}
	return out
}

func (h inspectionHeader) Write(io.Writer) error {
	panic(inspectionDenied("net/http.Header.Write"))
}

func (h inspectionHeader) WriteSubset(io.Writer, map[string]bool) error {
	panic(inspectionDenied("net/http.Header.WriteSubset"))
}

type inspectionCookie struct {
	Name        string
	Value       string
	Path        string
	Domain      string
	Expires     time.Time
	Raw         string
	RawExpires  string
	MaxAge      int
	Secure      bool
	HttpOnly    bool
	SameSite    int
	Partitioned bool
	Quoted      bool
	Unparsed    []string
}

func (c *inspectionCookie) String() string {
	if c == nil {
		return ""
	}
	return c.Name + "=" + c.Value
}

func (c *inspectionCookie) Valid() error {
	if c == nil || strings.TrimSpace(c.Name) == "" {
		return inspectionDenied("net/http.Cookie.Valid")
	}
	return nil
}

type inspectionRequest struct {
	Method           string
	URL              *url.URL
	Proto            string
	ProtoMajor       int
	ProtoMinor       int
	Header           inspectionHeader
	Body             io.ReadCloser
	GetBody          func() (io.ReadCloser, error)
	ContentLength    int64
	TransferEncoding []string
	Close            bool
	Host             string
	Form             map[string][]string
	PostForm         map[string][]string
	Trailer          inspectionHeader
	RemoteAddr       string
	RequestURI       string
	Pattern          string
	ctx              context.Context
	pathValues       map[string]string
}

func (r *inspectionRequest) ParseMultipartForm(int64) error {
	panic(inspectionDenied("net/http.Request.ParseMultipartForm"))
}

func (r *inspectionRequest) ParseForm() error {
	panic(inspectionDenied("net/http.Request.ParseForm"))
}

func (r *inspectionRequest) FormFile(string) (any, any, error) {
	panic(inspectionDenied("net/http.Request.FormFile"))
}

func (r *inspectionRequest) MultipartReader() (any, error) {
	panic(inspectionDenied("net/http.Request.MultipartReader"))
}

func (r *inspectionRequest) Write(io.Writer) error {
	panic(inspectionDenied("net/http.Request.Write"))
}

func (r *inspectionRequest) WriteProxy(io.Writer) error {
	panic(inspectionDenied("net/http.Request.WriteProxy"))
}

func (r *inspectionRequest) Context() context.Context {
	if r != nil && r.ctx != nil {
		return r.ctx
	}
	return context.Background()
}

func (r *inspectionRequest) WithContext(ctx context.Context) *inspectionRequest {
	clone := r.Clone()
	if clone != nil {
		clone.ctx = ctx
	}
	return clone
}

func (r *inspectionRequest) Clone() *inspectionRequest {
	if r == nil {
		return nil
	}
	clone := *r
	clone.Header = r.Header.Clone()
	clone.Trailer = r.Trailer.Clone()
	clone.Form = cloneStringSliceMap(r.Form)
	clone.PostForm = cloneStringSliceMap(r.PostForm)
	if r.pathValues != nil {
		clone.pathValues = make(map[string]string, len(r.pathValues))
		for key, value := range r.pathValues {
			clone.pathValues[key] = value
		}
	}
	return &clone
}

func cloneStringSliceMap(in map[string][]string) map[string][]string {
	if in == nil {
		return nil
	}
	out := make(map[string][]string, len(in))
	for key, values := range in {
		out[key] = append([]string(nil), values...)
	}
	return out
}

func (r *inspectionRequest) BasicAuth() (string, string, bool) {
	if r == nil {
		return "", "", false
	}
	auth := r.Header.Get("Authorization")
	const prefix = "Basic "
	if !strings.HasPrefix(auth, prefix) {
		return "", "", false
	}
	decoded := strings.TrimPrefix(auth, prefix)
	user, pass, ok := strings.Cut(decoded, ":")
	if !ok {
		return "", "", false
	}
	return user, pass, true
}

func (r *inspectionRequest) SetBasicAuth(username, password string) {
	if r != nil {
		if r.Header == nil {
			r.Header = make(inspectionHeader)
		}
		r.Header.Set("Authorization", "Basic "+username+":"+password)
	}
}

func (r *inspectionRequest) Cookie(name string) (*inspectionCookie, error) {
	if r == nil || r.Header == nil {
		return nil, inspectionDenied("net/http.Request.Cookie")
	}
	return &inspectionCookie{Name: name, Value: r.Header.Get("Cookie")}, nil
}

func (r *inspectionRequest) Cookies() []*inspectionCookie {
	if r == nil || r.Header == nil {
		return nil
	}
	raw := r.Header.Get("Cookie")
	if raw == "" {
		return nil
	}
	var out []*inspectionCookie
	for _, part := range strings.Split(raw, ";") {
		name, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok {
			out = append(out, &inspectionCookie{Name: name, Value: value})
		}
	}
	return out
}

func (r *inspectionRequest) AddCookie(cookie *inspectionCookie) {
	if r == nil || cookie == nil {
		return
	}
	if r.Header == nil {
		r.Header = make(inspectionHeader)
	}
	existing := r.Header.Get("Cookie")
	value := cookie.Name + "=" + cookie.Value
	if existing != "" {
		value = existing + "; " + value
	}
	r.Header.Set("Cookie", value)
}

func (r *inspectionRequest) UserAgent() string {
	if r == nil {
		return ""
	}
	return r.Header.Get("User-Agent")
}

func (r *inspectionRequest) Referer() string {
	if r == nil {
		return ""
	}
	return r.Header.Get("Referer")
}

func (r *inspectionRequest) FormValue(key string) string {
	if r == nil {
		return ""
	}
	if values := r.Form[key]; len(values) > 0 {
		return values[0]
	}
	return ""
}

func (r *inspectionRequest) PostFormValue(key string) string {
	if r == nil {
		return ""
	}
	if values := r.PostForm[key]; len(values) > 0 {
		return values[0]
	}
	return ""
}

func (r *inspectionRequest) PathValue(name string) string {
	if r == nil || r.pathValues == nil {
		return ""
	}
	return r.pathValues[name]
}

func (r *inspectionRequest) SetPathValue(name, value string) {
	if r == nil {
		return
	}
	if r.pathValues == nil {
		r.pathValues = make(map[string]string)
	}
	r.pathValues[name] = value
}

func (r *inspectionRequest) ProtoAtLeast(major, minor int) bool {
	if r == nil {
		return false
	}
	return r.ProtoMajor > major || r.ProtoMajor == major && r.ProtoMinor >= minor
}

type inspectionResponse struct {
	Status           string
	StatusCode       int
	Proto            string
	ProtoMajor       int
	ProtoMinor       int
	Header           inspectionHeader
	Body             io.ReadCloser
	ContentLength    int64
	TransferEncoding []string
	Close            bool
	Uncompressed     bool
	Trailer          inspectionHeader
	Request          *inspectionRequest
}

func (r *inspectionResponse) Write(io.Writer) error {
	panic(inspectionDenied("net/http.Response.Write"))
}

func (r *inspectionResponse) Cookies() []*inspectionCookie {
	if r == nil || r.Header == nil {
		return nil
	}
	var out []*inspectionCookie
	for _, raw := range r.Header.Values("Set-Cookie") {
		name, value, ok := strings.Cut(raw, "=")
		if ok {
			name = strings.TrimSpace(name)
			value, _, _ = strings.Cut(value, ";")
			out = append(out, &inspectionCookie{Name: name, Value: strings.TrimSpace(value)})
		}
	}
	return out
}

func (r *inspectionResponse) ProtoAtLeast(major, minor int) bool {
	if r == nil {
		return false
	}
	return r.ProtoMajor > major || r.ProtoMajor == major && r.ProtoMinor >= minor
}

type inspectionClient struct {
	Timeout       time.Duration
	Transport     any
	CheckRedirect any
	Jar           any
}

func (*inspectionClient) Do(*inspectionRequest) (*inspectionResponse, error) {
	panic(inspectionDenied("net/http.Client.Do"))
}

func (*inspectionClient) Get(string) (*inspectionResponse, error) {
	panic(inspectionDenied("net/http.Client.Get"))
}

func (*inspectionClient) Head(string) (*inspectionResponse, error) {
	panic(inspectionDenied("net/http.Client.Head"))
}

func (*inspectionClient) Post(string, string, io.Reader) (*inspectionResponse, error) {
	panic(inspectionDenied("net/http.Client.Post"))
}

func (*inspectionClient) PostForm(string, map[string][]string) (*inspectionResponse, error) {
	panic(inspectionDenied("net/http.Client.PostForm"))
}

func (*inspectionClient) CloseIdleConnections() {
	panic(inspectionDenied("net/http.Client.CloseIdleConnections"))
}

func inspectionHTTPBindings() map[string]reflect.Value {
	return map[string]reflect.Value{
		"Client":        reflect.ValueOf((*inspectionClient)(nil)),
		"DefaultClient": reflect.ValueOf(&inspectionClient{}),
		"Request":       reflect.ValueOf((*inspectionRequest)(nil)),
		"Response":      reflect.ValueOf((*inspectionResponse)(nil)),
		"Header":        reflect.ValueOf((*inspectionHeader)(nil)),
		"Cookie":        reflect.ValueOf((*inspectionCookie)(nil)),
	}
}

type inspectionTemplate struct{}

type inspectionFuncMap map[string]any

func (*inspectionTemplate) Execute(io.Writer, any) error {
	panic(inspectionDenied("text/template.Template.Execute"))
}

func (*inspectionTemplate) ExecuteTemplate(io.Writer, string, any) error {
	panic(inspectionDenied("text/template.Template.ExecuteTemplate"))
}

func (*inspectionTemplate) Parse(string) (*inspectionTemplate, error) {
	panic(inspectionDenied("text/template.Template.Parse"))
}

func (*inspectionTemplate) ParseFiles(...string) (*inspectionTemplate, error) {
	panic(inspectionDenied("text/template.Template.ParseFiles"))
}

func (*inspectionTemplate) ParseGlob(string) (*inspectionTemplate, error) {
	panic(inspectionDenied("text/template.Template.ParseGlob"))
}

func (*inspectionTemplate) ParseFS(fs.FS, ...string) (*inspectionTemplate, error) {
	panic(inspectionDenied("text/template.Template.ParseFS"))
}

func (*inspectionTemplate) AddParseTree(string, any) (*inspectionTemplate, error) {
	panic(inspectionDenied("text/template.Template.AddParseTree"))
}

func (*inspectionTemplate) Clone() (*inspectionTemplate, error) {
	panic(inspectionDenied("text/template.Template.Clone"))
}

func (*inspectionTemplate) Copy() *inspectionTemplate {
	panic(inspectionDenied("text/template.Template.Copy"))
}

func (*inspectionTemplate) Delims(string, string) *inspectionTemplate {
	panic(inspectionDenied("text/template.Template.Delims"))
}

func (*inspectionTemplate) Funcs(inspectionFuncMap) *inspectionTemplate {
	panic(inspectionDenied("text/template.Template.Funcs"))
}

func (*inspectionTemplate) Lookup(string) *inspectionTemplate {
	panic(inspectionDenied("text/template.Template.Lookup"))
}

func (*inspectionTemplate) Name() string {
	panic(inspectionDenied("text/template.Template.Name"))
}

func (*inspectionTemplate) New(string) *inspectionTemplate {
	panic(inspectionDenied("text/template.Template.New"))
}

func (*inspectionTemplate) Option(...string) *inspectionTemplate {
	panic(inspectionDenied("text/template.Template.Option"))
}

func (*inspectionTemplate) DefinedTemplates() string {
	panic(inspectionDenied("text/template.Template.DefinedTemplates"))
}

func (*inspectionTemplate) Templates() []*inspectionTemplate {
	panic(inspectionDenied("text/template.Template.Templates"))
}

func inspectionTemplateBindings(pkg string) map[string]reflect.Value {
	deny := func(name string) {
		panic(inspectionDenied(pkg + "." + name))
	}
	return map[string]reflect.Value{
		"Template": reflect.ValueOf((*inspectionTemplate)(nil)),
		"FuncMap":  reflect.ValueOf((*inspectionFuncMap)(nil)),
		"New": reflect.ValueOf(func(string) *inspectionTemplate {
			deny("New")
			return nil
		}),
		"Must": reflect.ValueOf(func(*inspectionTemplate, error) *inspectionTemplate {
			deny("Must")
			return nil
		}),
		"ParseFiles": reflect.ValueOf(func(...string) (*inspectionTemplate, error) {
			deny("ParseFiles")
			return nil, nil
		}),
		"ParseGlob": reflect.ValueOf(func(string) (*inspectionTemplate, error) {
			deny("ParseGlob")
			return nil, nil
		}),
		"ParseFS": reflect.ValueOf(func(fs.FS, ...string) (*inspectionTemplate, error) {
			deny("ParseFS")
			return nil, nil
		}),
		"HTMLEscape": reflect.ValueOf(func(io.Writer, []byte) {
			deny("HTMLEscape")
		}),
		"HTMLEscapeString": reflect.ValueOf(func(string) string {
			deny("HTMLEscapeString")
			return ""
		}),
		"HTMLEscaper": reflect.ValueOf(func(...any) string {
			deny("HTMLEscaper")
			return ""
		}),
		"JSEscape": reflect.ValueOf(func(io.Writer, []byte) {
			deny("JSEscape")
		}),
		"JSEscapeString": reflect.ValueOf(func(string) string {
			deny("JSEscapeString")
			return ""
		}),
		"JSEscaper": reflect.ValueOf(func(...any) string {
			deny("JSEscaper")
			return ""
		}),
		"URLQueryEscaper": reflect.ValueOf(func(...any) string {
			deny("URLQueryEscaper")
			return ""
		}),
	}
}

type inspectionLogger struct{}

func (*inspectionLogger) Fatal(...any) {
	panic(inspectionDenied("log.Logger.Fatal"))
}

func (*inspectionLogger) Fatalf(string, ...any) {
	panic(inspectionDenied("log.Logger.Fatalf"))
}

func (*inspectionLogger) Fatalln(...any) {
	panic(inspectionDenied("log.Logger.Fatalln"))
}

func (*inspectionLogger) Flags() int {
	panic(inspectionDenied("log.Logger.Flags"))
}

func (*inspectionLogger) Output(int, string) error {
	panic(inspectionDenied("log.Logger.Output"))
}

func (*inspectionLogger) Panic(...any) {
	panic(inspectionDenied("log.Logger.Panic"))
}

func (*inspectionLogger) Panicf(string, ...any) {
	panic(inspectionDenied("log.Logger.Panicf"))
}

func (*inspectionLogger) Panicln(...any) {
	panic(inspectionDenied("log.Logger.Panicln"))
}

func (*inspectionLogger) Prefix() string {
	panic(inspectionDenied("log.Logger.Prefix"))
}

func (*inspectionLogger) Print(...any) {
	panic(inspectionDenied("log.Logger.Print"))
}

func (*inspectionLogger) Printf(string, ...any) {
	panic(inspectionDenied("log.Logger.Printf"))
}

func (*inspectionLogger) Println(...any) {
	panic(inspectionDenied("log.Logger.Println"))
}

func (*inspectionLogger) SetFlags(int) {
	panic(inspectionDenied("log.Logger.SetFlags"))
}

func (*inspectionLogger) SetOutput(io.Writer) {
	panic(inspectionDenied("log.Logger.SetOutput"))
}

func (*inspectionLogger) SetPrefix(string) {
	panic(inspectionDenied("log.Logger.SetPrefix"))
}

func (*inspectionLogger) Writer() io.Writer {
	panic(inspectionDenied("log.Logger.Writer"))
}
