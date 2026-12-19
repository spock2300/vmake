package yaegibase

import (
	"bufio"
	"context"
	htmltemplate "html/template"
	"io"
	"io/fs"
	"mime"
	"mime/multipart"
	"net/http"
	stdcookiejar "net/http/cookiejar"
	"net/textproto"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	texttemplate "text/template"
	"time"
)

type inspectionHeader map[string][]string

func (h inspectionHeader) Get(key string) string {
	return textproto.MIMEHeader(h).Get(key)
}

func (h inspectionHeader) Values(key string) []string {
	return textproto.MIMEHeader(h).Values(key)
}

func (h inspectionHeader) Set(key, value string) {
	textproto.MIMEHeader(h).Set(key, value)
}

func (h inspectionHeader) Add(key, value string) {
	textproto.MIMEHeader(h).Add(key, value)
}

func (h inspectionHeader) Del(key string) {
	textproto.MIMEHeader(h).Del(key)
}

func (h inspectionHeader) Clone() inspectionHeader {
	if h == nil {
		return nil
	}
	return inspectionHeader(http.Header(h).Clone())
}

func (h inspectionHeader) Write(io.Writer) error {
	panic(inspectionDenied("net/http.Header.Write"))
}

func (h inspectionHeader) WriteSubset(io.Writer, map[string]bool) error {
	panic(inspectionDenied("net/http.Header.WriteSubset"))
}

type inspectionSameSite int

const (
	inspectionSameSiteDefaultMode inspectionSameSite = iota + 1
	inspectionSameSiteLaxMode
	inspectionSameSiteStrictMode
	inspectionSameSiteNoneMode
)

type inspectionCookie struct {
	Name        string
	Value       string
	Quoted      bool
	Path        string
	Domain      string
	Expires     time.Time
	RawExpires  string
	MaxAge      int
	Secure      bool
	HttpOnly    bool
	SameSite    inspectionSameSite
	Partitioned bool
	Raw         string
	Unparsed    []string
}

func (c *inspectionCookie) toHTTP() *http.Cookie {
	if c == nil {
		return nil
	}
	return &http.Cookie{
		Name:        c.Name,
		Value:       c.Value,
		Quoted:      c.Quoted,
		Path:        c.Path,
		Domain:      c.Domain,
		Expires:     c.Expires,
		RawExpires:  c.RawExpires,
		MaxAge:      c.MaxAge,
		Secure:      c.Secure,
		HttpOnly:    c.HttpOnly,
		SameSite:    http.SameSite(c.SameSite),
		Partitioned: c.Partitioned,
		Raw:         c.Raw,
		Unparsed:    append([]string(nil), c.Unparsed...),
	}
}

func inspectionCookieFromHTTP(c *http.Cookie) *inspectionCookie {
	if c == nil {
		return nil
	}
	return &inspectionCookie{
		Name:        c.Name,
		Value:       c.Value,
		Quoted:      c.Quoted,
		Path:        c.Path,
		Domain:      c.Domain,
		Expires:     c.Expires,
		RawExpires:  c.RawExpires,
		MaxAge:      c.MaxAge,
		Secure:      c.Secure,
		HttpOnly:    c.HttpOnly,
		SameSite:    inspectionSameSite(c.SameSite),
		Partitioned: c.Partitioned,
		Raw:         c.Raw,
		Unparsed:    append([]string(nil), c.Unparsed...),
	}
}

func (c *inspectionCookie) String() string {
	if c == nil || !inspectionIsToken(c.Name) {
		return ""
	}
	const extraCookieLength = 110
	var b strings.Builder
	b.Grow(len(c.Name) + len(c.Value) + len(c.Domain) + len(c.Path) + extraCookieLength)
	b.WriteString(c.Name)
	b.WriteByte('=')
	b.WriteString(inspectionSanitizeCookieValue(c.Value, c.Quoted))
	if c.Path != "" {
		b.WriteString("; Path=")
		b.WriteString(inspectionSanitizeCookiePath(c.Path))
	}
	if c.Domain != "" && inspectionValidCookieDomain(c.Domain) {
		d := c.Domain
		if d[0] == '.' {
			d = d[1:]
		}
		b.WriteString("; Domain=")
		b.WriteString(d)
	}
	var buf [len(http.TimeFormat)]byte
	if inspectionValidCookieExpires(c.Expires) {
		b.WriteString("; Expires=")
		b.Write(c.Expires.UTC().AppendFormat(buf[:0], http.TimeFormat))
	}
	if c.MaxAge > 0 {
		b.WriteString("; Max-Age=")
		b.WriteString(strconv.Itoa(c.MaxAge))
	} else if c.MaxAge < 0 {
		b.WriteString("; Max-Age=0")
	}
	if c.HttpOnly {
		b.WriteString("; HttpOnly")
	}
	if c.Secure {
		b.WriteString("; Secure")
	}
	switch c.SameSite {
	case inspectionSameSiteDefaultMode:
	case inspectionSameSiteNoneMode:
		b.WriteString("; SameSite=None")
	case inspectionSameSiteLaxMode:
		b.WriteString("; SameSite=Lax")
	case inspectionSameSiteStrictMode:
		b.WriteString("; SameSite=Strict")
	}
	if c.Partitioned {
		b.WriteString("; Partitioned")
	}
	return b.String()
}

func (c *inspectionCookie) Valid() error {
	return c.toHTTP().Valid()
}

func inspectionIsToken(v string) bool {
	if v == "" {
		return false
	}
	for i := 0; i < len(v); i++ {
		b := v[i]
		if 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9' {
			continue
		}
		switch b {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		default:
			return false
		}
	}
	return true
}

func inspectionValidCookieDomain(v string) bool {
	return (&http.Cookie{Name: "x", Domain: v}).Valid() == nil
}

func inspectionValidCookieExpires(t time.Time) bool {
	return t.Year() >= 1601
}

func inspectionValidCookieValueByte(b byte) bool {
	return 0x20 <= b && b < 0x7f && b != '"' && b != ';' && b != '\\'
}

func inspectionValidCookiePathByte(b byte) bool {
	return 0x20 <= b && b < 0x7f && b != ';'
}

func inspectionSanitizeCookieValue(v string, quoted bool) string {
	v = inspectionSanitizeCookieBytes(inspectionValidCookieValueByte, v)
	if strings.ContainsAny(v, " ,") || quoted {
		return `"` + v + `"`
	}
	return v
}

func inspectionSanitizeCookiePath(v string) string {
	return inspectionSanitizeCookieBytes(inspectionValidCookiePathByte, v)
}

func inspectionSanitizeCookieBytes(valid func(byte) bool, v string) string {
	ok := true
	for i := 0; i < len(v); i++ {
		if !valid(v[i]) {
			ok = false
			break
		}
	}
	if ok {
		return v
	}
	buf := make([]byte, 0, len(v))
	for i := 0; i < len(v); i++ {
		if b := v[i]; valid(b) {
			buf = append(buf, b)
		}
	}
	return string(buf)
}

func inspectionSanitizeCookieName(n string) string {
	n = strings.ReplaceAll(n, "\n", "-")
	return strings.ReplaceAll(n, "\r", "-")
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
	Form             url.Values
	PostForm         url.Values
	MultipartForm    any
	Trailer          inspectionHeader
	RemoteAddr       string
	RequestURI       string
	TLS              any
	Cancel           <-chan struct{}
	Response         *inspectionResponse
	Pattern          string
	ctx              context.Context
	pathValues       map[string]string
}

func (r *inspectionRequest) toHTTP() *http.Request {
	return &http.Request{
		Method:           r.Method,
		URL:              r.URL,
		Proto:            r.Proto,
		ProtoMajor:       r.ProtoMajor,
		ProtoMinor:       r.ProtoMinor,
		Header:           http.Header(r.Header),
		Body:             r.Body,
		GetBody:          r.GetBody,
		ContentLength:    r.ContentLength,
		TransferEncoding: r.TransferEncoding,
		Close:            r.Close,
		Host:             r.Host,
		Form:             r.Form,
		PostForm:         r.PostForm,
		Trailer:          http.Header(r.Trailer),
		RemoteAddr:       r.RemoteAddr,
		RequestURI:       r.RequestURI,
		Cancel:           r.Cancel,
	}
}

func inspectionRequestFromHTTP(r *http.Request, ctx context.Context) *inspectionRequest {
	if r == nil {
		return nil
	}
	out := &inspectionRequest{
		Method:           r.Method,
		URL:              r.URL,
		Proto:            r.Proto,
		ProtoMajor:       r.ProtoMajor,
		ProtoMinor:       r.ProtoMinor,
		Header:           inspectionHeader(r.Header),
		Body:             r.Body,
		GetBody:          r.GetBody,
		ContentLength:    r.ContentLength,
		TransferEncoding: r.TransferEncoding,
		Close:            r.Close,
		Host:             r.Host,
		Form:             r.Form,
		PostForm:         r.PostForm,
		Trailer:          inspectionHeader(r.Trailer),
		RemoteAddr:       r.RemoteAddr,
		RequestURI:       r.RequestURI,
		Cancel:           r.Cancel,
		Pattern:          r.Pattern,
		ctx:              ctx,
	}
	if ctx == nil && r.Context() != nil {
		out.ctx = context.Background()
	}
	if out.ctx == nil {
		out.ctx = context.Background()
	}
	return out
}

func (r *inspectionRequest) ParseMultipartForm(int64) error {
	panic(inspectionDenied("net/http.Request.ParseMultipartForm"))
}

func (r *inspectionRequest) ParseForm() error {
	hr := r.toHTTP()
	err := hr.ParseForm()
	r.Form = hr.Form
	r.PostForm = hr.PostForm
	return err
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
	if ctx == nil {
		panic("nil context")
	}
	clone := *r
	clone.ctx = ctx
	return &clone
}

func (r *inspectionRequest) Clone(ctx context.Context) *inspectionRequest {
	if ctx == nil {
		panic("nil context")
	}
	clone := *r
	clone.ctx = ctx
	if r.URL != nil {
		urlCopy := *r.URL
		clone.URL = &urlCopy
	} else {
		clone.URL = nil
	}
	clone.Header = r.Header.Clone()
	clone.Trailer = r.Trailer.Clone()
	if r.TransferEncoding != nil {
		clone.TransferEncoding = append([]string(nil), r.TransferEncoding...)
	}
	clone.Form = cloneURLValues(r.Form)
	clone.PostForm = cloneURLValues(r.PostForm)
	if r.pathValues != nil {
		clone.pathValues = make(map[string]string, len(r.pathValues))
		for key, value := range r.pathValues {
			clone.pathValues[key] = value
		}
	}
	return &clone
}

func cloneURLValues(in url.Values) url.Values {
	if in == nil {
		return nil
	}
	out := make(url.Values, len(in))
	for key, values := range in {
		out[key] = append([]string(nil), values...)
	}
	return out
}

func (r *inspectionRequest) BasicAuth() (string, string, bool) {
	return r.toHTTP().BasicAuth()
}

func (r *inspectionRequest) SetBasicAuth(username, password string) {
	r.toHTTP().SetBasicAuth(username, password)
}

func (r *inspectionRequest) Cookie(name string) (*inspectionCookie, error) {
	c, err := r.toHTTP().Cookie(name)
	if err != nil {
		return nil, err
	}
	return inspectionCookieFromHTTP(c), nil
}

func (r *inspectionRequest) Cookies() []*inspectionCookie {
	cookies := r.toHTTP().Cookies()
	out := make([]*inspectionCookie, len(cookies))
	for i, c := range cookies {
		out[i] = inspectionCookieFromHTTP(c)
	}
	return out
}

func (r *inspectionRequest) CookiesNamed(name string) []*inspectionCookie {
	cookies := r.toHTTP().CookiesNamed(name)
	out := make([]*inspectionCookie, len(cookies))
	for i, c := range cookies {
		out[i] = inspectionCookieFromHTTP(c)
	}
	return out
}

func (r *inspectionRequest) AddCookie(cookie *inspectionCookie) {
	s := inspectionSanitizeCookieName(cookie.Name) + "=" + inspectionSanitizeCookieValue(cookie.Value, cookie.Quoted)
	if existing := r.Header.Get("Cookie"); existing != "" {
		r.Header.Set("Cookie", existing+"; "+s)
	} else {
		r.Header.Set("Cookie", s)
	}
}

func (r *inspectionRequest) UserAgent() string {
	return r.Header.Get("User-Agent")
}

func (r *inspectionRequest) Referer() string {
	return r.Header.Get("Referer")
}

func (r *inspectionRequest) parseMultipartValues() {
	if r.Form == nil {
		_ = r.ParseForm()
	}
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/form-data" || params["boundary"] == "" || r.Body == nil {
		return
	}
	mr := multipart.NewReader(r.Body, params["boundary"])
	for {
		part, err := mr.NextPart()
		if err != nil {
			return
		}
		name := part.FormName()
		if name == "" || part.FileName() != "" {
			_ = part.Close()
			continue
		}
		value, err := io.ReadAll(part)
		_ = part.Close()
		if err != nil {
			return
		}
		if r.PostForm == nil {
			r.PostForm = make(url.Values)
		}
		if r.Form == nil {
			r.Form = make(url.Values)
		}
		r.PostForm[name] = append(r.PostForm[name], string(value))
		r.Form[name] = append(r.Form[name], string(value))
	}
}

func (r *inspectionRequest) FormValue(key string) string {
	if r == nil {
		return ""
	}
	if r.Form == nil {
		r.parseMultipartValues()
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
	if r.PostForm == nil {
		r.parseMultipartValues()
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
	TLS              any
}

func inspectionResponseFromHTTP(r *http.Response) *inspectionResponse {
	if r == nil {
		return nil
	}
	out := &inspectionResponse{
		Status:           r.Status,
		StatusCode:       r.StatusCode,
		Proto:            r.Proto,
		ProtoMajor:       r.ProtoMajor,
		ProtoMinor:       r.ProtoMinor,
		Header:           inspectionHeader(r.Header),
		Body:             r.Body,
		ContentLength:    r.ContentLength,
		TransferEncoding: r.TransferEncoding,
		Close:            r.Close,
		Uncompressed:     r.Uncompressed,
		Trailer:          inspectionHeader(r.Trailer),
	}
	if r.Request != nil {
		out.Request = inspectionRequestFromHTTP(r.Request, context.Background())
	}
	return out
}

func (r *inspectionResponse) Write(io.Writer) error {
	panic(inspectionDenied("net/http.Response.Write"))
}

func (r *inspectionResponse) Cookies() []*inspectionCookie {
	if r == nil {
		return nil
	}
	cookies := (&http.Response{Header: http.Header(r.Header)}).Cookies()
	if cookies == nil {
		return nil
	}
	out := make([]*inspectionCookie, len(cookies))
	for i, c := range cookies {
		out[i] = inspectionCookieFromHTTP(c)
	}
	return out
}

func (r *inspectionResponse) Location() (*url.URL, error) {
	if r == nil {
		panic(inspectionDenied("net/http.Response.Location"))
	}
	location := r.Header.Get("Location")
	if location == "" {
		return nil, http.ErrNoLocation
	}
	if r.Request != nil && r.Request.URL != nil {
		return r.Request.URL.Parse(location)
	}
	return url.Parse(location)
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

func (*inspectionClient) PostForm(string, url.Values) (*inspectionResponse, error) {
	panic(inspectionDenied("net/http.Client.PostForm"))
}

func (*inspectionClient) CloseIdleConnections() {
	panic(inspectionDenied("net/http.Client.CloseIdleConnections"))
}

type inspectionRoundTripper interface {
	RoundTrip(*inspectionRequest) (*inspectionResponse, error)
}

type inspectionRoundTripperWrapper struct {
	IValue     any
	WRoundTrip func(*inspectionRequest) (*inspectionResponse, error)
}

func (w inspectionRoundTripperWrapper) RoundTrip(req *inspectionRequest) (*inspectionResponse, error) {
	return w.WRoundTrip(req)
}

type inspectionCookieJar interface {
	SetCookies(*url.URL, []*inspectionCookie)
	Cookies(*url.URL) []*inspectionCookie
}

type inspectionCookieJarWrapper struct {
	IValue      any
	WCookies    func(*url.URL) []*inspectionCookie
	WSetCookies func(*url.URL, []*inspectionCookie)
}

func (w inspectionCookieJarWrapper) Cookies(u *url.URL) []*inspectionCookie {
	return w.WCookies(u)
}

func (w inspectionCookieJarWrapper) SetCookies(u *url.URL, cookies []*inspectionCookie) {
	w.WSetCookies(u, cookies)
}

type inspectionPublicSuffixList interface {
	PublicSuffix(string) string
	String() string
}

type inspectionPublicSuffixListWrapper struct {
	IValue        any
	WPublicSuffix func(string) string
	WString       func() string
}

func (w inspectionPublicSuffixListWrapper) PublicSuffix(domain string) string {
	return w.WPublicSuffix(domain)
}

func (w inspectionPublicSuffixListWrapper) String() string {
	return w.WString()
}

func inspectionInterfaceWrapperBindings() map[string]reflect.Value {
	return map[string]reflect.Value{
		"_inspectionRoundTripper":     reflect.ValueOf((*inspectionRoundTripperWrapper)(nil)),
		"_inspectionCookieJar":        reflect.ValueOf((*inspectionCookieJarWrapper)(nil)),
		"_inspectionPublicSuffixList": reflect.ValueOf((*inspectionPublicSuffixListWrapper)(nil)),
	}
}

type inspectionTransport struct {
	Proxy                  any
	OnProxyConnectResponse any
	DialContext            any
	Dial                   any
	DialTLSContext         any
	DialTLS                any
	TLSClientConfig        any
	TLSHandshakeTimeout    time.Duration
	DisableKeepAlives      bool
	DisableCompression     bool
	MaxIdleConns           int
	MaxIdleConnsPerHost    int
	MaxConnsPerHost        int
	IdleConnTimeout        time.Duration
	ResponseHeaderTimeout  time.Duration
	ExpectContinueTimeout  time.Duration
	TLSNextProto           any
	ProxyConnectHeader     inspectionHeader
	GetProxyConnectHeader  any
	MaxResponseHeaderBytes int64
	WriteBufferSize        int
	ReadBufferSize         int
	ForceAttemptHTTP2      bool
	HTTP2                  any
	Protocols              any
}

func (*inspectionTransport) RoundTrip(*inspectionRequest) (*inspectionResponse, error) {
	panic(inspectionDenied("net/http.Transport.RoundTrip"))
}

func (*inspectionTransport) Clone() *inspectionTransport {
	panic(inspectionDenied("net/http.Transport.Clone"))
}

func (*inspectionTransport) CloseIdleConnections() {
	panic(inspectionDenied("net/http.Transport.CloseIdleConnections"))
}

func (*inspectionTransport) RegisterProtocol(string, inspectionRoundTripper) {
	panic(inspectionDenied("net/http.Transport.RegisterProtocol"))
}

func (*inspectionTransport) CancelRequest(*inspectionRequest) {
	panic(inspectionDenied("net/http.Transport.CancelRequest"))
}

func (*inspectionTransport) NewClientConn(context.Context, string, string) (any, error) {
	panic(inspectionDenied("net/http.Transport.NewClientConn"))
}

type inspectionCookieOptions struct {
	PublicSuffixList inspectionPublicSuffixList
}

type inspectionJar struct {
	host *stdcookiejar.Jar
}

func (j *inspectionJar) Cookies(u *url.URL) []*inspectionCookie {
	if j == nil || j.host == nil {
		return nil
	}
	cookies := j.host.Cookies(u)
	out := make([]*inspectionCookie, len(cookies))
	for i, c := range cookies {
		out[i] = inspectionCookieFromHTTP(c)
	}
	return out
}

func (j *inspectionJar) SetCookies(u *url.URL, cookies []*inspectionCookie) {
	if j == nil || j.host == nil {
		return
	}
	hostCookies := make([]*http.Cookie, len(cookies))
	for i, c := range cookies {
		hostCookies[i] = c.toHTTP()
	}
	j.host.SetCookies(u, hostCookies)
}

type cookiejarSuffixListAdapter struct {
	list inspectionPublicSuffixList
}

func (a cookiejarSuffixListAdapter) PublicSuffix(domain string) string {
	if a.list == nil {
		return ""
	}
	return a.list.PublicSuffix(domain)
}

func (a cookiejarSuffixListAdapter) String() string {
	if a.list == nil {
		return ""
	}
	return a.list.String()
}

func inspectionCookieJarNew(opts *inspectionCookieOptions) (*inspectionJar, error) {
	var hostOpts *stdcookiejar.Options
	if opts != nil && opts.PublicSuffixList != nil {
		hostOpts = &stdcookiejar.Options{PublicSuffixList: cookiejarSuffixListAdapter{list: opts.PublicSuffixList}}
	}
	jar, err := stdcookiejar.New(hostOpts)
	if err != nil {
		return nil, err
	}
	return &inspectionJar{host: jar}, nil
}

func inspectionCookieJarBindings() map[string]reflect.Value {
	return map[string]reflect.Value{
		"Jar":              reflect.ValueOf((*inspectionJar)(nil)),
		"Options":          reflect.ValueOf((*inspectionCookieOptions)(nil)),
		"PublicSuffixList": reflect.ValueOf((*inspectionPublicSuffixList)(nil)),
		"New":              reflect.ValueOf(inspectionCookieJarNew),
	}
}

func inspectionNewRequest(method, rawURL string, body io.Reader) (*inspectionRequest, error) {
	r, err := http.NewRequest(method, rawURL, body)
	if err != nil {
		return nil, err
	}
	return inspectionRequestFromHTTP(r, r.Context()), nil
}

func inspectionNewRequestWithContext(ctx context.Context, method, rawURL string, body io.Reader) (*inspectionRequest, error) {
	r, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, err
	}
	return inspectionRequestFromHTTP(r, ctx), nil
}

func inspectionParseCookie(line string) ([]*inspectionCookie, error) {
	cookies, err := http.ParseCookie(line)
	if err != nil {
		return nil, err
	}
	out := make([]*inspectionCookie, len(cookies))
	for i, c := range cookies {
		out[i] = inspectionCookieFromHTTP(c)
	}
	return out, nil
}

func inspectionParseSetCookie(line string) (*inspectionCookie, error) {
	c, err := http.ParseSetCookie(line)
	if err != nil {
		return nil, err
	}
	return inspectionCookieFromHTTP(c), nil
}

func inspectionReadRequest(r *bufio.Reader) (*inspectionRequest, error) {
	hr, err := http.ReadRequest(r)
	if err != nil {
		return nil, err
	}
	return inspectionRequestFromHTTP(hr, context.Background()), nil
}

func inspectionReadResponse(r *bufio.Reader, req *inspectionRequest) (*inspectionResponse, error) {
	var hrReq *http.Request
	if req != nil {
		hrReq = req.toHTTP()
	}
	hr, err := http.ReadResponse(r, hrReq)
	if err != nil {
		return nil, err
	}
	return inspectionResponseFromHTTP(hr), nil
}

func inspectionProxyURL(fixedURL *url.URL) func(*inspectionRequest) (*url.URL, error) {
	proxy := http.ProxyURL(fixedURL)
	return func(req *inspectionRequest) (*url.URL, error) {
		var hr *http.Request
		if req != nil {
			hr = req.toHTTP()
		}
		return proxy(hr)
	}
}

func inspectionProxyFromEnvironment(req *inspectionRequest) (*url.URL, error) {
	var hr *http.Request
	if req != nil {
		hr = req.toHTTP()
	}
	return http.ProxyFromEnvironment(hr)
}

func inspectionHTTPBindings() map[string]reflect.Value {
	return map[string]reflect.Value{
		"Client":                reflect.ValueOf((*inspectionClient)(nil)),
		"DefaultClient":         reflect.ValueOf(&inspectionClient{}),
		"Request":               reflect.ValueOf((*inspectionRequest)(nil)),
		"Response":              reflect.ValueOf((*inspectionResponse)(nil)),
		"Header":                reflect.ValueOf((*inspectionHeader)(nil)),
		"Cookie":                reflect.ValueOf((*inspectionCookie)(nil)),
		"SameSite":              reflect.ValueOf((*inspectionSameSite)(nil)),
		"SameSiteDefaultMode":   reflect.ValueOf(inspectionSameSiteDefaultMode),
		"SameSiteLaxMode":       reflect.ValueOf(inspectionSameSiteLaxMode),
		"SameSiteStrictMode":    reflect.ValueOf(inspectionSameSiteStrictMode),
		"SameSiteNoneMode":      reflect.ValueOf(inspectionSameSiteNoneMode),
		"ErrNoCookie":           reflect.ValueOf(http.ErrNoCookie),
		"ErrNoLocation":         reflect.ValueOf(http.ErrNoLocation),
		"CanonicalHeaderKey":    reflect.ValueOf(http.CanonicalHeaderKey),
		"NewRequest":            reflect.ValueOf(inspectionNewRequest),
		"NewRequestWithContext": reflect.ValueOf(inspectionNewRequestWithContext),
		"ParseCookie":           reflect.ValueOf(inspectionParseCookie),
		"ParseSetCookie":        reflect.ValueOf(inspectionParseSetCookie),
		"RoundTripper":          reflect.ValueOf((*inspectionRoundTripper)(nil)),
		"CookieJar":             reflect.ValueOf((*inspectionCookieJar)(nil)),
		"ParseHTTPVersion":      reflect.ValueOf(http.ParseHTTPVersion),
		"ParseTime":             reflect.ValueOf(http.ParseTime),
		"StatusText":            reflect.ValueOf(http.StatusText),
		"DetectContentType":     reflect.ValueOf(http.DetectContentType),
		"ReadRequest":           reflect.ValueOf(inspectionReadRequest),
		"ReadResponse":          reflect.ValueOf(inspectionReadResponse),
		"ProxyURL":              reflect.ValueOf(inspectionProxyURL),
		"ProxyFromEnvironment":  reflect.ValueOf(inspectionProxyFromEnvironment),
		"Transport":             reflect.ValueOf((*inspectionTransport)(nil)),
		"DefaultTransport":      reflect.ValueOf(&inspectionTransport{}),
	}
}

type inspectionTemplate struct {
	Tree any
	text *texttemplate.Template
	html *htmltemplate.Template
}

type inspectionFuncMap map[string]any

type inspectionExecError struct {
	Name string
	Err  error
}

func (e inspectionExecError) Error() string {
	return texttemplate.ExecError{Name: e.Name, Err: e.Err}.Error()
}

func (e inspectionExecError) Unwrap() error {
	return e.Err
}

type inspectionErrorCode int

type inspectionTemplateError struct {
	ErrorCode   inspectionErrorCode
	Node        any
	Name        string
	Line        int
	Description string
}

func (e *inspectionTemplateError) Error() string {
	if e == nil {
		return ""
	}
	return (&htmltemplate.Error{
		ErrorCode:   htmltemplate.ErrorCode(e.ErrorCode),
		Name:        e.Name,
		Line:        e.Line,
		Description: e.Description,
	}).Error()
}

func inspectionTemplateWrap(host any) *inspectionTemplate {
	switch t := host.(type) {
	case *texttemplate.Template:
		return &inspectionTemplate{text: t}
	case *htmltemplate.Template:
		return &inspectionTemplate{html: t}
	}
	return nil
}

func (t *inspectionTemplate) Execute(io.Writer, any) error {
	panic(inspectionDenied("text/template.Template.Execute"))
}

func (t *inspectionTemplate) ExecuteTemplate(io.Writer, string, any) error {
	panic(inspectionDenied("text/template.Template.ExecuteTemplate"))
}

func (t *inspectionTemplate) Parse(string) (*inspectionTemplate, error) {
	panic(inspectionDenied("text/template.Template.Parse"))
}

func (t *inspectionTemplate) ParseFiles(...string) (*inspectionTemplate, error) {
	panic(inspectionDenied("text/template.Template.ParseFiles"))
}

func (t *inspectionTemplate) ParseGlob(string) (*inspectionTemplate, error) {
	panic(inspectionDenied("text/template.Template.ParseGlob"))
}

func (t *inspectionTemplate) ParseFS(fs.FS, ...string) (*inspectionTemplate, error) {
	panic(inspectionDenied("text/template.Template.ParseFS"))
}

func (t *inspectionTemplate) AddParseTree(string, any) (*inspectionTemplate, error) {
	panic(inspectionDenied("text/template.Template.AddParseTree"))
}

func (t *inspectionTemplate) Clone() (*inspectionTemplate, error) {
	if t == nil {
		return nil, nil
	}
	if t.html != nil {
		c, err := t.html.Clone()
		if err != nil {
			return nil, err
		}
		return &inspectionTemplate{html: c}, nil
	}
	if t.text != nil {
		c, err := t.text.Clone()
		if err != nil {
			return nil, err
		}
		return &inspectionTemplate{text: c}, nil
	}
	return nil, nil
}

func (t *inspectionTemplate) Delims(left, right string) *inspectionTemplate {
	if t == nil {
		return nil
	}
	if t.html != nil {
		return &inspectionTemplate{html: t.html.Delims(left, right)}
	}
	if t.text != nil {
		return &inspectionTemplate{text: t.text.Delims(left, right)}
	}
	return t
}

func (t *inspectionTemplate) Funcs(funcMap inspectionFuncMap) *inspectionTemplate {
	if t == nil {
		return nil
	}
	fm := texttemplate.FuncMap(funcMap)
	if t.html != nil {
		return &inspectionTemplate{html: t.html.Funcs(fm)}
	}
	if t.text != nil {
		return &inspectionTemplate{text: t.text.Funcs(fm)}
	}
	return t
}

func (t *inspectionTemplate) Lookup(name string) *inspectionTemplate {
	if t == nil {
		return nil
	}
	if t.html != nil {
		found := t.html.Lookup(name)
		if found == nil {
			return nil
		}
		return &inspectionTemplate{html: found}
	}
	if t.text != nil {
		found := t.text.Lookup(name)
		if found == nil {
			return nil
		}
		return &inspectionTemplate{text: found}
	}
	return nil
}

func (t *inspectionTemplate) Name() string {
	if t == nil {
		return ""
	}
	if t.html != nil {
		return t.html.Name()
	}
	if t.text != nil {
		return t.text.Name()
	}
	return ""
}

func (t *inspectionTemplate) New(name string) *inspectionTemplate {
	if t == nil {
		return nil
	}
	if t.html != nil {
		return &inspectionTemplate{html: t.html.New(name)}
	}
	if t.text != nil {
		return &inspectionTemplate{text: t.text.New(name)}
	}
	return t
}

func (t *inspectionTemplate) Option(opt ...string) *inspectionTemplate {
	if t == nil {
		return nil
	}
	if t.html != nil {
		return &inspectionTemplate{html: t.html.Option(opt...)}
	}
	if t.text != nil {
		return &inspectionTemplate{text: t.text.Option(opt...)}
	}
	return t
}

func (t *inspectionTemplate) DefinedTemplates() string {
	if t == nil {
		return ""
	}
	if t.html != nil {
		return t.html.DefinedTemplates()
	}
	if t.text != nil {
		return t.text.DefinedTemplates()
	}
	return ""
}

func (t *inspectionTemplate) Templates() []*inspectionTemplate {
	if t == nil {
		return nil
	}
	if t.html != nil {
		templates := t.html.Templates()
		out := make([]*inspectionTemplate, len(templates))
		for i, item := range templates {
			out[i] = &inspectionTemplate{html: item}
		}
		return out
	}
	if t.text != nil {
		templates := t.text.Templates()
		out := make([]*inspectionTemplate, len(templates))
		for i, item := range templates {
			out[i] = &inspectionTemplate{text: item}
		}
		return out
	}
	return nil
}

type inspectionHTML string
type inspectionHTMLAttr string
type inspectionCSS string
type inspectionJS string
type inspectionJSStr string
type inspectionURL string
type inspectionSrcset string

func inspectionTemplateBindings(pkg string) map[string]reflect.Value {
	isHTML := pkg == "html/template"
	deny := func(name string) {
		panic(inspectionDenied(pkg + "." + name))
	}
	httpEscapeString := func(s string) string {
		if isHTML {
			return htmltemplate.HTMLEscapeString(s)
		}
		return texttemplate.HTMLEscapeString(s)
	}
	httpEscaper := func(args ...any) string {
		if isHTML {
			return htmltemplate.HTMLEscaper(args...)
		}
		return texttemplate.HTMLEscaper(args...)
	}
	jsEscapeString := func(s string) string {
		if isHTML {
			return htmltemplate.JSEscapeString(s)
		}
		return texttemplate.JSEscapeString(s)
	}
	jsEscaper := func(args ...any) string {
		if isHTML {
			return htmltemplate.JSEscaper(args...)
		}
		return texttemplate.JSEscaper(args...)
	}
	urlQueryEscaper := func(args ...any) string {
		if isHTML {
			return htmltemplate.URLQueryEscaper(args...)
		}
		return texttemplate.URLQueryEscaper(args...)
	}
	bindings := map[string]reflect.Value{
		"Template": reflect.ValueOf((*inspectionTemplate)(nil)),
		"FuncMap":  reflect.ValueOf((*inspectionFuncMap)(nil)),
		"New": reflect.ValueOf(func(name string) *inspectionTemplate {
			if isHTML {
				return &inspectionTemplate{html: htmltemplate.New(name)}
			}
			return &inspectionTemplate{text: texttemplate.New(name)}
		}),
		"Must": reflect.ValueOf(func(t *inspectionTemplate, err error) *inspectionTemplate {
			if err != nil {
				panic(err)
			}
			return t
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
		"HTMLEscape": reflect.ValueOf(func(w io.Writer, b []byte) {
			if isHTML {
				htmltemplate.HTMLEscape(w, b)
				return
			}
			texttemplate.HTMLEscape(w, b)
		}),
		"HTMLEscapeString": reflect.ValueOf(httpEscapeString),
		"HTMLEscaper":      reflect.ValueOf(httpEscaper),
		"JSEscape": reflect.ValueOf(func(w io.Writer, b []byte) {
			if isHTML {
				htmltemplate.JSEscape(w, b)
				return
			}
			texttemplate.JSEscape(w, b)
		}),
		"JSEscapeString":  reflect.ValueOf(jsEscapeString),
		"JSEscaper":       reflect.ValueOf(jsEscaper),
		"URLQueryEscaper": reflect.ValueOf(urlQueryEscaper),
	}
	if isHTML {
		bindings["IsTrue"] = reflect.ValueOf(func(val any) (bool, bool) {
			return htmltemplate.IsTrue(val)
		})
		bindings["HTML"] = reflect.ValueOf((*inspectionHTML)(nil))
		bindings["HTMLAttr"] = reflect.ValueOf((*inspectionHTMLAttr)(nil))
		bindings["CSS"] = reflect.ValueOf((*inspectionCSS)(nil))
		bindings["JS"] = reflect.ValueOf((*inspectionJS)(nil))
		bindings["JSStr"] = reflect.ValueOf((*inspectionJSStr)(nil))
		bindings["URL"] = reflect.ValueOf((*inspectionURL)(nil))
		bindings["Srcset"] = reflect.ValueOf((*inspectionSrcset)(nil))
		bindings["ErrorCode"] = reflect.ValueOf((*inspectionErrorCode)(nil))
		bindings["Error"] = reflect.ValueOf((*inspectionTemplateError)(nil))
		bindings["OK"] = reflect.ValueOf(inspectionErrorCode(htmltemplate.OK))
		for name, value := range map[string]htmltemplate.ErrorCode{
			"ErrAmbigContext":      htmltemplate.ErrAmbigContext,
			"ErrBadHTML":           htmltemplate.ErrBadHTML,
			"ErrBranchEnd":         htmltemplate.ErrBranchEnd,
			"ErrEndContext":        htmltemplate.ErrEndContext,
			"ErrJSTemplate":        htmltemplate.ErrJSTemplate,
			"ErrNoSuchTemplate":    htmltemplate.ErrNoSuchTemplate,
			"ErrOutputContext":     htmltemplate.ErrOutputContext,
			"ErrPartialCharset":    htmltemplate.ErrPartialCharset,
			"ErrPartialEscape":     htmltemplate.ErrPartialEscape,
			"ErrPredefinedEscaper": htmltemplate.ErrPredefinedEscaper,
			"ErrRangeLoopReentry":  htmltemplate.ErrRangeLoopReentry,
			"ErrSlashAmbig":        htmltemplate.ErrSlashAmbig,
		} {
			bindings[name] = reflect.ValueOf(inspectionErrorCode(value))
		}
	} else {
		bindings["IsTrue"] = reflect.ValueOf(func(val any) (bool, bool) {
			return texttemplate.IsTrue(val)
		})
		bindings["ExecError"] = reflect.ValueOf((*inspectionExecError)(nil))
	}
	return bindings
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
