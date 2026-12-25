package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

var allowedOutbounds = map[string]bool{
	"ss":     true,
	"trojan": true,
	"anytls": true,
	"vless":  true,
	"direct": true,
	"reject": true,
	"dns":    true,
}

var keptOutboundFiles = map[string]bool{
	"base.go":        true,
	"util.go":        true,
	"direct.go":      true,
	"reject.go":      true,
	"dns.go":         true,
	"shadowsocks.go": true,
	"trojan.go":      true,
	"anytls.go":      true,
	"vless.go":       true,
	"reality.go":     true,
	"ech.go":         true,
	"restls.go":      true,
	"jls.go":         true,
	"shadowtls.go":   true,
}

var allowedInbounds = map[string]bool{
	"redir":  true,
	"tproxy": true,
	"tun":    true,
	"mixed":  true,
	"socks":  true,
	"http":   true,
}

var keptInboundFiles = map[string]bool{
	"base.go":    true,
	"auth.go":    true,
	"reality.go": true,
	"redir.go":   true,
	"tproxy.go":  true,
	"tun.go":     true,
	"mixed.go":   true,
	"socks.go":   true,
	"http.go":    true,
}

var builtinTypes = map[string]bool{
	"bool": true, "string": true,
	"int": true, "int8": true, "int16": true, "int32": true, "int64": true,
	"uint": true, "uint8": true, "uint16": true, "uint32": true, "uint64": true, "uintptr": true,
	"byte": true, "rune": true, "float32": true, "float64": true, "any": true,
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintf(os.Stderr, "Usage: %s <mihomo-source-dir>\n", os.Args[0])
		os.Exit(1)
	}
	root := os.Args[1]

	must(pruneAdapterParser(filepath.Join(root, "adapter/parser.go")))
	must(pruneDirKeepPureTypes(filepath.Join(root, "adapter/outbound"), keptOutboundFiles))

	must(pruneShadowSocksPlugins(filepath.Join(root, "adapter/outbound/shadowsocks.go")))

	must(pruneSwitchFile(filepath.Join(root, "listener/parse.go"), "ParseListener", allowedInbounds))
	must(pruneDirKeepPureTypes(filepath.Join(root, "listener/inbound"), keptInboundFiles))
	must(pruneLegacyServerListeners(filepath.Join(root, "listener/listener.go")))

	must(pruneGeneratorCmd(filepath.Join(root, "component/generator/cmd.go")))

	must(replaceDirWithStub(filepath.Join(root, "transport/kcptun"), "stub.go", kcptunStub))
	must(replaceDirWithStub(filepath.Join(root, "transport/restls"), "stub.go", restlsStub))
	must(replaceDirWithStub(filepath.Join(root, "transport/jls"), "stub.go", jlsStub))
}

func must(err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "trim error: %v\n", err)
		os.Exit(1)
	}
}

func pruneAdapterParser(path string) error {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return err
	}
	fn := findFunc(f, "ParseProxy")
	if fn == nil {
		return fmt.Errorf("ParseProxy not found in %s", path)
	}
	keptCases, err := filterSwitchInBlock(fn.Body, allowedOutbounds)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if keptCases != len(allowedOutbounds) {
		return fmt.Errorf("%s: matched %d/%d allowed outbound cases", path, keptCases, len(allowedOutbounds))
	}
	if err := replaceIfBody(f, "muxOption.Enabled", `_ = proxy.Close(); return nil, fmt.Errorf("smux is disabled in this build")`); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return writeFormatted(fset, f, "", path)
}

func pruneShadowSocksPlugins(path string) error {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return err
	}
	if err := replaceIfBody(f, "option.Plugin == kcptun.Mode", `return nil, fmt.Errorf("ss %s initialize kcptun-plugin error: kcptun is disabled in this build", addr)`); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return writeFormatted(fset, f, "", path)
}

// replaceIfBody requires exactly one match so that upstream refactors fail the build.
func replaceIfBody(f *ast.File, cond, bodySrc string) error {
	var matches []*ast.IfStmt
	var formatErr error
	ast.Inspect(f, func(n ast.Node) bool {
		ifStmt, ok := n.(*ast.IfStmt)
		if !ok {
			return true
		}
		var buf bytes.Buffer
		if err := format.Node(&buf, token.NewFileSet(), ifStmt.Cond); err != nil {
			formatErr = err
			return false
		}
		if buf.String() == cond {
			matches = append(matches, ifStmt)
		}
		return true
	})
	if formatErr != nil {
		return formatErr
	}
	if len(matches) != 1 {
		return fmt.Errorf("matched %d branches for %q, want 1", len(matches), cond)
	}
	stmts, err := parseStmtList(bodySrc)
	if err != nil {
		return err
	}
	matches[0].Body.List = stmts
	return nil
}

func pruneSwitchFile(path, funcName string, allow map[string]bool) error {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return err
	}
	fn := findFunc(f, funcName)
	if fn == nil {
		return fmt.Errorf("%s not found in %s", funcName, path)
	}
	kept, err := filterSwitchInBlock(fn.Body, allow)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if kept != len(allow) {
		return fmt.Errorf("%s: matched %d/%d allowed cases", path, kept, len(allow))
	}
	return writeFormatted(fset, f, "", path)
}

func pruneGeneratorCmd(path string) error {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return err
	}
	fn := findFunc(f, "Main")
	if fn == nil {
		return fmt.Errorf("Main not found in %s", path)
	}
	for _, stmt := range fn.Body.List {
		sw, ok := stmt.(*ast.SwitchStmt)
		if !ok {
			continue
		}
		var body []ast.Stmt
		for _, s := range sw.Body.List {
			cc, ok := s.(*ast.CaseClause)
			if ok && caseMatchesAny(cc, map[string]bool{"sudoku-keypair": true}) {
				continue
			}
			body = append(body, s)
		}
		sw.Body.List = body
	}
	removeImports(f, map[string]bool{"github.com/metacubex/mihomo/transport/sudoku": true})
	return writeFormatted(fset, f, "", path)
}

func pruneLegacyServerListeners(path string) error {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return err
	}

	dropVars := map[string]bool{
		"shadowSocksListener": true,
		"vmessListener":       true,
		"tuicListener":        true,
		"ssMux":               true,
		"vmessMux":            true,
		"tuicMux":             true,
	}
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		var specs []ast.Spec
		for _, sp := range gd.Specs {
			vs, ok := sp.(*ast.ValueSpec)
			if ok && len(vs.Names) == 1 && dropVars[vs.Names[0].Name] {
				continue
			}
			specs = append(specs, sp)
		}
		gd.Specs = specs
	}

	disabledBodies := map[string]string{
		"ReCreateShadowSocks": `if len(shadowSocksConfig) > 0 { log.Errorln("ShadowSocks inbound server is disabled in this build") }`,
		"ReCreateVmess":       `if len(vmessConfig) > 0 { log.Errorln("Vmess inbound server is disabled in this build") }`,
		"ReCreateTuic":        `if config.Enable { log.Errorln("Tuic inbound server is disabled in this build") }`,
		"GetTuicConf":         `return LC.TuicServer{Enable: false}`,
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		if bodySrc, ok := disabledBodies[fn.Name.Name]; ok {
			stmts, err := parseStmtList(bodySrc)
			if err != nil {
				return fmt.Errorf("parse stub for %s: %w", fn.Name.Name, err)
			}
			fn.Body.List = stmts
			continue
		}
		if fn.Name.Name == "GetPorts" {
			var stmts []ast.Stmt
			for _, s := range fn.Body.List {
				if ifStmt, ok := s.(*ast.IfStmt); ok && (containsIdent(ifStmt, "shadowSocksListener") || containsIdent(ifStmt, "vmessListener")) {
					continue
				}
				stmts = append(stmts, s)
			}
			fn.Body.List = stmts
		}
	}

	removeImports(f, map[string]bool{
		"github.com/metacubex/mihomo/listener/shadowsocks":      true,
		"github.com/metacubex/mihomo/listener/sing_shadowsocks": true,
		"github.com/metacubex/mihomo/listener/sing_vmess":       true,
		"github.com/metacubex/mihomo/listener/tuic":             true,
	})
	return writeFormatted(fset, f, "", path)
}

func parseStmtList(src string) ([]ast.Stmt, error) {
	wrapped := "package p\nfunc f() {\n" + src + "\n}\n"
	f, err := parser.ParseFile(token.NewFileSet(), "", wrapped, 0)
	if err != nil {
		return nil, err
	}
	return f.Decls[0].(*ast.FuncDecl).Body.List, nil
}

func pruneDirKeepPureTypes(dir string, keepFiles map[string]bool) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasSuffix(name, ".go") {
			continue
		}
		full := filepath.Join(dir, name)
		if strings.HasSuffix(name, "_test.go") {
			if err := os.Remove(full); err != nil {
				return err
			}
			continue
		}
		if keepFiles[name] {
			continue
		}
		rawBytes, err := os.ReadFile(full)
		if err != nil {
			return err
		}
		buildHeader := extractBuildHeader(string(rawBytes))
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, full, rawBytes, 0)
		if err != nil {
			return err
		}
		pureNames := map[string]bool{}
		var typeSpecs []*ast.TypeSpec
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, sp := range gd.Specs {
				if ts, ok := sp.(*ast.TypeSpec); ok {
					typeSpecs = append(typeSpecs, ts)
				}
			}
		}
		for changed := true; changed; {
			changed = false
			for _, ts := range typeSpecs {
				if !pureNames[ts.Name.Name] && isPureBuiltinType(ts.Type, pureNames) {
					pureNames[ts.Name.Name] = true
					changed = true
				}
			}
		}
		if len(pureNames) == 0 {
			if err := os.Remove(full); err != nil {
				return err
			}
			continue
		}
		var newDecls []ast.Decl
		for _, ts := range typeSpecs {
			if pureNames[ts.Name.Name] {
				newDecls = append(newDecls, &ast.GenDecl{
					Tok:   token.TYPE,
					Specs: []ast.Spec{ts},
				})
			}
		}
		out := &ast.File{
			Name:  f.Name,
			Decls: newDecls,
		}
		if err := writeFormatted(fset, out, buildHeader, full); err != nil {
			return err
		}
	}
	return nil
}

func extractBuildHeader(src string) string {
	var header strings.Builder
	for _, line := range strings.Split(src, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "//go:build "), strings.HasPrefix(trimmed, "// +build "):
			header.WriteString(trimmed)
			header.WriteByte('\n')
		case trimmed == "", strings.HasPrefix(trimmed, "//"):
			continue
		default:
			return header.String()
		}
	}
	return header.String()
}

func isPureBuiltinType(expr ast.Expr, known map[string]bool) bool {
	switch t := expr.(type) {
	case *ast.Ident:
		return builtinTypes[t.Name] || known[t.Name]
	case *ast.StarExpr:
		return isPureBuiltinType(t.X, known)
	case *ast.ArrayType:
		return t.Len == nil && isPureBuiltinType(t.Elt, known)
	case *ast.MapType:
		return isPureBuiltinType(t.Key, known) && isPureBuiltinType(t.Value, known)
	case *ast.StructType:
		if t.Fields == nil {
			return true
		}
		for _, fl := range t.Fields.List {
			if !isPureBuiltinType(fl.Type, known) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func replaceDirWithStub(dir, filename, content string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, ent := range entries {
		full := filepath.Join(dir, ent.Name())
		if ent.IsDir() {
			if err := os.RemoveAll(full); err != nil {
				return err
			}
			continue
		}
		if strings.HasSuffix(ent.Name(), ".go") {
			if err := os.Remove(full); err != nil {
				return err
			}
		}
	}
	return os.WriteFile(filepath.Join(dir, filename), []byte(content), 0o644)
}

func findFunc(f *ast.File, name string) *ast.FuncDecl {
	for _, decl := range f.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == name {
			return fn
		}
	}
	return nil
}

func filterSwitchInBlock(blk *ast.BlockStmt, allow map[string]bool) (int, error) {
	matched := map[string]bool{}
	foundSwitch := false
	for _, stmt := range blk.List {
		sw, ok := stmt.(*ast.SwitchStmt)
		if !ok {
			continue
		}
		foundSwitch = true
		var newList []ast.Stmt
		for _, s := range sw.Body.List {
			cc, ok := s.(*ast.CaseClause)
			if !ok {
				newList = append(newList, s)
				continue
			}
			if cc.List == nil {
				newList = append(newList, cc)
				continue
			}
			var keptExprs []ast.Expr
			for _, e := range cc.List {
				lit, ok := e.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				val, err := strconv.Unquote(lit.Value)
				if err == nil && allow[val] {
					keptExprs = append(keptExprs, e)
					matched[val] = true
				}
			}
			if len(keptExprs) > 0 {
				cc.List = keptExprs
				newList = append(newList, cc)
			}
		}
		sw.Body.List = newList
		break
	}
	if !foundSwitch {
		return 0, fmt.Errorf("switch statement not found")
	}
	return len(matched), nil
}

func caseMatchesAny(cc *ast.CaseClause, targets map[string]bool) bool {
	for _, e := range cc.List {
		if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if val, err := strconv.Unquote(lit.Value); err == nil && targets[val] {
				return true
			}
		}
	}
	return false
}

func containsIdent(node ast.Node, name string) bool {
	found := false
	ast.Inspect(node, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == name {
			found = true
			return false
		}
		return !found
	})
	return found
}

func removeImports(f *ast.File, drop map[string]bool) {
	var newDecls []ast.Decl
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.IMPORT {
			newDecls = append(newDecls, decl)
			continue
		}
		var specs []ast.Spec
		for _, sp := range gd.Specs {
			is, ok := sp.(*ast.ImportSpec)
			if ok {
				p, _ := strconv.Unquote(is.Path.Value)
				if drop[p] {
					continue
				}
			}
			specs = append(specs, sp)
		}
		if len(specs) > 0 {
			gd.Specs = specs
			newDecls = append(newDecls, gd)
		}
	}
	f.Decls = newDecls
}

func writeFormatted(fset *token.FileSet, f *ast.File, header, path string) error {
	var buf bytes.Buffer
	if header != "" {
		buf.WriteString(header)
		buf.WriteByte('\n')
	}
	if err := format.Node(&buf, fset, f); err != nil {
		return fmt.Errorf("format %s: %w", path, err)
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

const kcptunStub = `package kcptun

import (
	"context"
	"errors"
	"net"
)

const Mode = "kcptun"

var errDisabled = errors.New("kcptun is disabled in this build")

type DialFn func(ctx context.Context) (net.PacketConn, net.Addr, error)

type Config struct {
	Key          string ` + "`json:\"key\"`" + `
	Crypt        string ` + "`json:\"crypt\"`" + `
	Mode         string ` + "`json:\"mode\"`" + `
	Conn         int    ` + "`json:\"conn\"`" + `
	AutoExpire   int    ` + "`json:\"autoexpire\"`" + `
	ScavengeTTL  int    ` + "`json:\"scavengettl\"`" + `
	MTU          int    ` + "`json:\"mtu\"`" + `
	RateLimit    int    ` + "`json:\"ratelimit\"`" + `
	SndWnd       int    ` + "`json:\"sndwnd\"`" + `
	RcvWnd       int    ` + "`json:\"rcvwnd\"`" + `
	DataShard    int    ` + "`json:\"datashard\"`" + `
	ParityShard  int    ` + "`json:\"parityshard\"`" + `
	DSCP         int    ` + "`json:\"dscp\"`" + `
	NoComp       bool   ` + "`json:\"nocomp\"`" + `
	AckNodelay   bool   ` + "`json:\"acknodelay\"`" + `
	NoDelay      int    ` + "`json:\"nodelay\"`" + `
	Interval     int    ` + "`json:\"interval\"`" + `
	Resend       int    ` + "`json:\"resend\"`" + `
	NoCongestion int    ` + "`json:\"nc\"`" + `
	SockBuf      int    ` + "`json:\"sockbuf\"`" + `
	SmuxVer      int    ` + "`json:\"smuxver\"`" + `
	SmuxBuf      int    ` + "`json:\"smuxbuf\"`" + `
	FrameSize    int    ` + "`json:\"framesize\"`" + `
	StreamBuf    int    ` + "`json:\"streambuf\"`" + `
	KeepAlive    int    ` + "`json:\"keepalive\"`" + `
}

type Client struct{}

func (c *Client) Close() error { return nil }

func (c *Client) OpenStream(ctx context.Context, dial DialFn) (net.Conn, error) {
	return nil, errDisabled
}

type Server struct{}

func NewServer(config Config) *Server { return &Server{} }

func (s *Server) Serve(pc net.PacketConn, handler func(net.Conn)) error {
	return errDisabled
}
`

const restlsStub = `package restls

import (
	"context"
	"errors"
	"net"
)

const Mode = "restls"

var errDisabled = errors.New("restls is disabled in this build")

type Config struct {
	ServerName         string
	NextProtos         []string
	InsecureSkipVerify bool
	ForceTLS12         bool
}

func (c *Config) Clone() *Config {
	if c == nil {
		return &Config{}
	}
	cp := *c
	return &cp
}

type ServerConfig struct {
	Addr        string
	Password    string
	ScriptStr   string
	ForwardAddr string
	Dial        func(ctx context.Context, network, addr string) (net.Conn, error)
}

func Server(ctx context.Context, conn net.Conn, cfg *ServerConfig) (net.Conn, error) {
	return nil, errDisabled
}

func NewRestlsConfig(serverName, password, versionHint, restlsScript, clientID string) (*Config, error) {
	return nil, errDisabled
}

func SetFingerprint(config *Config, fingerprint string, nameCertVerify string) error {
	return errDisabled
}

func SetNameCertVerify(config *Config, dnsName string) {}

func NewRestls(ctx context.Context, conn net.Conn, config *Config) (net.Conn, error) {
	return nil, errDisabled
}
`

const jlsStub = `package jls

import (
	"context"
	"errors"
	"net"
)

const Mode = "jls"

var (
	DefaultALPN          = []string{"h2", "http/1.1"}
	ErrJLSAuthFailed     = errors.New("jls: authentication failed")
	ErrFallbackCompleted = errors.New("jls: connection relayed to fallback")
	errDisabled          = errors.New("jls is disabled in this build")
)

type User struct {
	Username string
	Password string
}

type Config struct {
	User User
}

type ClientConfig struct {
	Config
	ServerName        string
	ALPN              []string
	ClientFingerprint string
}

type ServerConfig struct{}

func NewConfig(username, password string) (*Config, error) {
	return nil, errDisabled
}

func NewClientConfig(serverName, username, password string, alpn []string) (*ClientConfig, error) {
	return nil, errDisabled
}

func NewClient(ctx context.Context, conn net.Conn, config *ClientConfig) (net.Conn, error) {
	return nil, errDisabled
}

func NewServerConfig(sni, dest string, users []User, alpn []string, rateLimit uint64, dialContext func(context.Context, string, string) (net.Conn, error)) (*ServerConfig, error) {
	return nil, errDisabled
}

func Server(ctx context.Context, conn net.Conn, config *ServerConfig) (net.Conn, error) {
	return nil, errDisabled
}

func UserFromConn(conn net.Conn) (string, bool) {
	return "", false
}
`
