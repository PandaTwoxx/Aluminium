package install

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/PandaTwoxx/Aluminium/internal/client"
	"github.com/PandaTwoxx/Aluminium/internal/config"
	"github.com/PandaTwoxx/Aluminium/internal/graph"
	"github.com/PandaTwoxx/Aluminium/internal/prompt"
	"golang.org/x/term"
)

type InstalledPackage struct {
	Version string `json:"version"`
	Server  string `json:"server"`
	InstallDir string `json:"installDir,omitempty"`
}

type InstalledState struct {
	Packages map[string]InstalledPackage `json:"packages"`
}

func GetInstalledStateFilePath() (string, error) {
	dir, err := config.GetConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "installed.json"), nil
}

func LoadInstalledState() (*InstalledState, error) {
	path, err := GetInstalledStateFilePath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &InstalledState{Packages: make(map[string]InstalledPackage)}, nil
		}
		return nil, err
	}
	var state InstalledState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, err
	}
	if state.Packages == nil {
		state.Packages = make(map[string]InstalledPackage)
	}
	return &state, nil
}

func SaveInstalledState(state *InstalledState) error {
	path, err := GetInstalledStateFilePath()
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

var envVarOrder = []string{
	"PATH",
	"LD_LIBRARY_PATH",
	"DYLD_LIBRARY_PATH",
	"CPATH",
	"PKG_CONFIG_PATH",
	"CMAKE_PREFIX_PATH",
	"CPPFLAGS",
	"LDFLAGS",
	"OPENSSL_ROOT_DIR",
	"SSL_CERT_FILE",
	"SSL_CERT_DIR",
	"REQUESTS_CA_BUNDLE",
}

var hostStripPrefixes = []string{
	"/opt/homebrew",
	"/home/linuxbrew",
}

func filterPathComponents(pathVal string, stripPrefixes []string) string {
	if pathVal == "" {
		return ""
	}
	parts := strings.Split(pathVal, ":")
	var keep []string
	for _, p := range parts {
		if p == "" {
			continue
		}
		strip := false
		for _, prefix := range stripPrefixes {
			if strings.HasPrefix(p, prefix) {
				strip = true
				break
			}
		}
		if !strip {
			keep = append(keep, p)
		}
	}
	return strings.Join(keep, ":")
}

func SanitizeHostPaths(env []string, stripPrefixes []string) []string {
	pathVars := map[string]bool{
		"PATH":              true,
		"LD_LIBRARY_PATH":   true,
		"DYLD_LIBRARY_PATH": true,
		"CPATH":             true,
		"PKG_CONFIG_PATH":   true,
		"CMAKE_PREFIX_PATH": true,
	}

	var res []string
	for _, kv := range env {
		parts := strings.SplitN(kv, "=", 2)
		if len(parts) != 2 {
			res = append(res, kv)
			continue
		}
		key, val := parts[0], parts[1]
		if pathVars[key] {
			cleaned := filterPathComponents(val, stripPrefixes)
			if cleaned != "" {
				res = append(res, key+"="+cleaned)
			}
		} else {
			res = append(res, kv)
		}
	}
	return res
}

func findSSLCertBundle(installBase string) (string, string) {
	// 1. Search in installed packages under installBase
	entries, err := os.ReadDir(installBase)
	if err == nil {
		for _, entry := range entries {
			pkgDir := filepath.Join(installBase, entry.Name())
			candidateFile := filepath.Join(pkgDir, "etc", "ssl", "cert.pem")
			if _, err := os.Stat(candidateFile); err == nil {
				candidateDir := filepath.Join(pkgDir, "etc", "ssl", "certs")
				if _, err := os.Stat(candidateDir); err != nil {
					candidateDir = filepath.Dir(candidateFile)
				}
				return candidateFile, candidateDir
			}
			candidateFile = filepath.Join(pkgDir, "etc", "ssl", "certs", "ca-certificates.crt")
			if _, err := os.Stat(candidateFile); err == nil {
				return candidateFile, filepath.Dir(candidateFile)
			}
			candidateDir := filepath.Join(pkgDir, "etc", "ssl", "certs")
			if info, err := os.Stat(candidateDir); err == nil && info.IsDir() {
				return "", candidateDir
			}
		}
	}

	// 2. Standard system locations
	systemCertFiles := []string{
		"/etc/ssl/cert.pem",
		"/etc/ssl/certs/ca-certificates.crt",
		"/etc/pki/tls/cert.pem",
		"/etc/pki/tls/certs/ca-bundle.crt",
	}
	for _, certFile := range systemCertFiles {
		if _, err := os.Stat(certFile); err == nil {
			certDir := filepath.Dir(certFile)
			if info, err := os.Stat("/etc/ssl/certs"); err == nil && info.IsDir() {
				certDir = "/etc/ssl/certs"
			}
			return certFile, certDir
		}
	}

	systemCertDirs := []string{
		"/etc/ssl/certs",
		"/etc/pki/tls/certs",
	}
	for _, certDir := range systemCertDirs {
		if info, err := os.Stat(certDir); err == nil && info.IsDir() {
			return "", certDir
		}
	}

	return "", ""
}

func dedupe(slice []string) []string {
	seen := make(map[string]bool)
	var res []string
	for _, item := range slice {
		if item != "" && !seen[item] {
			seen[item] = true
			res = append(res, item)
		}
	}
	return res
}

func buildEnv(configDir string, state *InstalledState) []string {
	installBase := filepath.Join(configDir, "install")

	collected := map[string][]string{
		"PATH":              {},
		"LD_LIBRARY_PATH":   {},
		"DYLD_LIBRARY_PATH": {},
		"CPATH":             {},
		"PKG_CONFIG_PATH":   {},
		"CMAKE_PREFIX_PATH": {},
		"CPPFLAGS":          {},
		"LDFLAGS":           {},
		"OPENSSL_ROOT_DIR":  {},
	}

	for pkgName := range state.Packages {
		pkgDir := filepath.Join(installBase, pkgName)
		if state.Packages[pkgName].InstallDir != "" {
			pkgDir = state.Packages[pkgName].InstallDir
		}
		for envVar, pkgPaths := range collectEnvPathsFromPackage(pkgDir) {
			collected[envVar] = append(collected[envVar], pkgPaths...)
		}
		collected["CMAKE_PREFIX_PATH"] = append(collected["CMAKE_PREFIX_PATH"], pkgDir)
		if _, err := os.Stat(filepath.Join(pkgDir, "include", "openssl")); err == nil {
			collected["OPENSSL_ROOT_DIR"] = append(collected["OPENSSL_ROOT_DIR"], pkgDir)
		}
		if _, err := os.Stat(filepath.Join(pkgDir, "include")); err == nil {
			collected["CPPFLAGS"] = append(collected["CPPFLAGS"], "-I"+filepath.Join(pkgDir, "include"))
		}
		for _, libDir := range []string{"lib", "lib64"} {
			if _, err := os.Stat(filepath.Join(pkgDir, libDir)); err == nil {
				collected["LDFLAGS"] = append(collected["LDFLAGS"], "-L"+filepath.Join(pkgDir, libDir))
			}
		}
	}

	// Safe environment variables to pass through from host
	safeVars := map[string]bool{
		"HOME": true, "USER": true, "LOGNAME": true, "SHELL": true,
		"TERM": true, "LANG": true, "LC_ALL": true, "LC_CTYPE": true,
		"TMPDIR": true, "TZ": true, "CC": true, "CXX": true, "AR": true,
		"MAKE": true, "CMAKE": true,
	}

	var cleanEnv []string
	for _, kv := range os.Environ() {
		parts := strings.SplitN(kv, "=", 2)
		if len(parts) == 2 && safeVars[parts[0]] {
			cleanEnv = append(cleanEnv, kv)
		}
	}

	// Include PATH from host, but sanitize host brew paths
	hostPath := os.Getenv("PATH")
	if hostPath != "" {
		sanitizedHostPath := filterPathComponents(hostPath, hostStripPrefixes)
		if sanitizedHostPath != "" {
			collected["PATH"] = append(collected["PATH"], sanitizedHostPath)
		}
	}

	for _, varName := range []string{"PATH", "LD_LIBRARY_PATH", "DYLD_LIBRARY_PATH", "CPATH", "PKG_CONFIG_PATH", "CMAKE_PREFIX_PATH"} {
		paths := dedupe(collected[varName])
		if len(paths) > 0 {
			cleanEnv = append(cleanEnv, varName+"="+strings.Join(paths, ":"))
		}
	}

	if flags := dedupe(collected["CPPFLAGS"]); len(flags) > 0 {
		cleanEnv = append(cleanEnv, "CPPFLAGS="+strings.Join(flags, " "))
	}
	if flags := dedupe(collected["LDFLAGS"]); len(flags) > 0 {
		cleanEnv = append(cleanEnv, "LDFLAGS="+strings.Join(flags, " "))
	}
	if roots := dedupe(collected["OPENSSL_ROOT_DIR"]); len(roots) > 0 {
		cleanEnv = append(cleanEnv, "OPENSSL_ROOT_DIR="+roots[0])
	}

	certFile, certDir := findSSLCertBundle(installBase)
	if certFile != "" {
		cleanEnv = append(cleanEnv, "SSL_CERT_FILE="+certFile)
		cleanEnv = append(cleanEnv, "REQUESTS_CA_BUNDLE="+certFile)
	}
	if certDir != "" {
		cleanEnv = append(cleanEnv, "SSL_CERT_DIR="+certDir)
	}

	return cleanEnv
}

func envVarsForInstallDir(rel string) []string {
	rel = filepath.ToSlash(rel)
	switch rel {
	case "bin", "sbin":
		return []string{"PATH"}
	case "lib", "lib64":
		return []string{"LD_LIBRARY_PATH", "DYLD_LIBRARY_PATH"}
	case "include":
		return []string{"CPATH"}
	case "lib/pkgconfig", "lib64/pkgconfig", "share/pkgconfig":
		return []string{"PKG_CONFIG_PATH"}
	}

	parts := strings.Split(rel, "/")
	if len(parts) == 0 {
		return nil
	}

	switch parts[len(parts)-1] {
	case "bin", "sbin":
		return []string{"PATH"}
	case "lib", "lib64":
		return []string{"LD_LIBRARY_PATH", "DYLD_LIBRARY_PATH"}
	case "include":
		return []string{"CPATH"}
	case "pkgconfig":
		if len(parts) >= 2 {
			parent := parts[len(parts)-2]
			if parent == "lib" || parent == "lib64" || (len(parts) == 2 && parts[0] == "share") {
				return []string{"PKG_CONFIG_PATH"}
			}
		}
	}

	return nil
}

func streamCommand(cmd *exec.Cmd, verbose bool, onLine func(string)) error {
	if verbose {
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd.Stdout = writer
	cmd.Stderr = writer
	if err := cmd.Start(); err != nil {
		writer.Close()
		reader.Close()
		return err
	}
	linesDone := make(chan struct{})
	go func() {
		scanner := bufio.NewScanner(reader)
		for scanner.Scan() {
			onLine(scanner.Text())
		}
		close(linesDone)
	}()
	err = cmd.Wait()
	writer.Close()
	<-linesDone
	reader.Close()
	return err
}

func hasInstallLayout(dir string) bool {
	for _, sub := range []string{"bin", "lib", "lib64", "include", "sbin"} {
		info, err := os.Stat(filepath.Join(dir, sub))
		if err == nil && info.IsDir() {
			return true
		}
	}
	return false
}

// normalizeExtractedLayout hoists a single top-level directory from tarballs
// such as mypkg-1.0/bin/... into install/mypkg/bin/...
func normalizeExtractedLayout(destDir string) error {
	if hasInstallLayout(destDir) {
		return nil
	}

	entries, err := os.ReadDir(destDir)
	if err != nil {
		return err
	}
	if len(entries) != 1 || !entries[0].IsDir() {
		return nil
	}

	nested := filepath.Join(destDir, entries[0].Name())
	if !hasInstallLayout(nested) {
		return nil
	}

	innerEntries, err := os.ReadDir(nested)
	if err != nil {
		return err
	}
	for _, entry := range innerEntries {
		if err := os.Rename(filepath.Join(nested, entry.Name()), filepath.Join(destDir, entry.Name())); err != nil {
			return fmt.Errorf("failed to normalize install layout: %w", err)
		}
	}
	return os.Remove(nested)
}

func collectEnvPathsFromPackage(pkgDir string) map[string][]string {
	paths := map[string][]string{
		"PATH":              {},
		"LD_LIBRARY_PATH":   {},
		"DYLD_LIBRARY_PATH": {},
		"CPATH":             {},
		"PKG_CONFIG_PATH":   {},
	}

	_ = filepath.WalkDir(pkgDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}

		rel, err := filepath.Rel(pkgDir, path)
		if err != nil || rel == "." {
			return nil
		}

		for _, envVar := range envVarsForInstallDir(rel) {
			paths[envVar] = append(paths[envVar], path)
		}
		return nil
	})

	return paths
}

// RegenerateEnvFile scans all installed package directories and writes
// ~/.aluminium/env with exports for PATH, LD_LIBRARY_PATH, DYLD_LIBRARY_PATH,
// CPATH and PKG_CONFIG_PATH based on any bin/, lib/, include/, lib/pkgconfig/
// subdirectories that exist.
func RegenerateEnvFile(state *InstalledState) error {
	configDir, err := config.GetConfigDir()
	if err != nil {
		return err
	}
	installBase := filepath.Join(configDir, "install")

	collected := map[string][]string{
		"PATH":              {},
		"LD_LIBRARY_PATH":   {},
		"DYLD_LIBRARY_PATH": {},
		"CPATH":             {},
		"PKG_CONFIG_PATH":   {},
		"CMAKE_PREFIX_PATH": {},
		"CPPFLAGS":          {},
		"LDFLAGS":           {},
		"OPENSSL_ROOT_DIR":  {},
	}

	for pkgName := range state.Packages {
		pkgDir := filepath.Join(installBase, pkgName)
		if state.Packages[pkgName].InstallDir != "" {
			pkgDir = state.Packages[pkgName].InstallDir
		}
		for envVar, pkgPaths := range collectEnvPathsFromPackage(pkgDir) {
			collected[envVar] = append(collected[envVar], pkgPaths...)
		}
		collected["CMAKE_PREFIX_PATH"] = append(collected["CMAKE_PREFIX_PATH"], pkgDir)
		if _, err := os.Stat(filepath.Join(pkgDir, "include", "openssl")); err == nil {
			collected["OPENSSL_ROOT_DIR"] = []string{pkgDir}
		}
		if _, err := os.Stat(filepath.Join(pkgDir, "include")); err == nil {
			collected["CPPFLAGS"] = append(collected["CPPFLAGS"], "-I"+filepath.Join(pkgDir, "include"))
		}
		for _, libDir := range []string{"lib", "lib64"} {
			if _, err := os.Stat(filepath.Join(pkgDir, libDir)); err == nil {
				collected["LDFLAGS"] = append(collected["LDFLAGS"], "-L"+filepath.Join(pkgDir, libDir))
			}
		}
	}

	// Also scan top-level install/ directory for flat installs
	for envVar, pkgPaths := range collectEnvPathsFromPackage(installBase) {
		collected[envVar] = append(collected[envVar], pkgPaths...)
	}

	for k, v := range collected {
		collected[k] = dedupe(v)
	}

	certFile, certDir := findSSLCertBundle(installBase)

	var sb strings.Builder
	sb.WriteString("# Aluminium package manager environment\n")
	sb.WriteString("# Auto-generated — do not edit manually.\n")
	sb.WriteString("# Source this file in your shell config: source ~/.aluminium/env\n\n")
	sb.WriteString("alias al=\"aluminium\"\n\n")

	for _, envVar := range envVarOrder {
		paths := collected[envVar]
		if envVar == "SSL_CERT_FILE" || envVar == "REQUESTS_CA_BUNDLE" {
			if certFile != "" {
				sb.WriteString(fmt.Sprintf("export %s=\"%s\"\n", envVar, certFile))
			}
			continue
		}
		if envVar == "SSL_CERT_DIR" {
			if certDir != "" {
				sb.WriteString(fmt.Sprintf("export %s=\"%s\"\n", envVar, certDir))
			}
			continue
		}
		if len(paths) == 0 {
			continue
		}
		if envVar == "CPPFLAGS" || envVar == "LDFLAGS" {
			sb.WriteString(fmt.Sprintf("export %s=\"%s ${%s}\"\n", envVar, strings.Join(paths, " "), envVar))
			continue
		}
		joined := strings.Join(paths, ":")
		if envVar == "OPENSSL_ROOT_DIR" {
			sb.WriteString(fmt.Sprintf("export %s=\"%s\"\n", envVar, joined))
			continue
		}
		sb.WriteString(fmt.Sprintf("export %s=\"%s:$%s\"\n", envVar, joined, envVar))
	}

	envPath := filepath.Join(configDir, "env")
	if err := os.WriteFile(envPath, []byte(sb.String()), 0644); err != nil {
		return err
	}

	return nil
}

// EnsureShellSourced checks the user's shell config file (~/.zshrc or
// ~/.bash_profile) for the `source ~/.aluminium/env` line and appends it
// if it is missing, printing a message to the user either way.
func EnsureShellSourced() {
	configDir, err := config.GetConfigDir()
	if err != nil {
		return
	}
	envPath := filepath.Join(configDir, "env")
	sourceLine := fmt.Sprintf("source \"%s\"", envPath)

	// Determine which shell config to use
	shell := os.Getenv("SHELL")
	var rcFile string
	switch {
	case strings.Contains(shell, "zsh"):
		rcFile = filepath.Join(os.Getenv("HOME"), ".zshrc")
	case strings.Contains(shell, "bash"):
		rcFile = filepath.Join(os.Getenv("HOME"), ".bash_profile")
	default:
		fmt.Printf("\nTo apply environment changes, add the following to your shell config:\n  %s\n", sourceLine)
		return
	}

	data, err := os.ReadFile(rcFile)
	if err == nil && strings.Contains(string(data), sourceLine) {
		// Already sourced — silently update env file only
		return
	}

	// Append the source line
	f, err := os.OpenFile(rcFile, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0644)
	if err != nil {
		fmt.Printf("\nTo apply environment changes, add the following to your shell config:\n  %s\n", sourceLine)
		return
	}
	defer f.Close()

	_, _ = fmt.Fprintf(f, "\n# Added by Aluminium package manager\n%s\n", sourceLine)
	fmt.Printf("✓ Added '%s' to %s\n", sourceLine, rcFile)
	fmt.Println("  Run `source " + rcFile + "` or open a new terminal to apply changes.")
}

func confirmBuildFromSource(cfg *config.Config, pkgName string) (bool, error) {
	msg := fmt.Sprintf("Prebuilt binary for package %s not found. Do you want to build it from source?", pkgName)
	if prompt.FromConfig(cfg) {
		return prompt.Confirm(msg, false)
	}
	return prompt.SimpleConfirm(msg, true)
}

func checkBuildSystem(buildSystem string) error {
	switch buildSystem {
	case "cmake":
		if _, err := exec.LookPath("cmake"); err != nil {
			return fmt.Errorf("Build system cmake is not installed. Please install cmake first in order to build this package.")
		}
	case "make":
		if _, err := exec.LookPath("make"); err != nil {
			return fmt.Errorf("Build system make is not installed. Please install make first in order to build this package.")
		}
	case "meson":
		if _, err := exec.LookPath("meson"); err != nil {
			return fmt.Errorf("Build system meson is not installed. Please install meson first in order to build this package.")
		}
	}
	return nil
}

func runScript(scriptContent, workingDir string) error {
	return runScriptWithEnv(scriptContent, workingDir, false, "", true, func(string) {})
}

func aluminiumEnvironment() []string {
	configDir, err := config.GetConfigDir()
	if err != nil {
		return os.Environ()
	}
	state, err := LoadInstalledState()
	if err != nil {
		state = &InstalledState{Packages: make(map[string]InstalledPackage)}
	}
	return buildEnv(configDir, state)
}

func runScriptWithEnv(scriptContent, workingDir string, forge bool, installDir string, verbose bool, onLine func(string)) error {
	scriptPath := filepath.Join(workingDir, "run_setup.sh")
	const envSource = `if [ -f "$HOME/.aluminium/env" ]; then
  source "$HOME/.aluminium/env"
fi
`
	err := os.WriteFile(scriptPath, []byte("#!/bin/bash\n"+envSource+scriptContent+"\n"), 0755)
	if err != nil {
		return err
	}
	defer os.Remove(scriptPath)

	cmd := exec.Command("bash", "run_setup.sh")
	cmd.Dir = workingDir
	cmd.Env = aluminiumEnvironment()
	if forge {
		cmd.Env = append(cmd.Env, "ALUMINIUM_INSTALL_DIR="+installDir)
	}
	return streamCommand(cmd, verbose, onLine)
}

func configureBuildScript(packageName, script string) string {
	return script
}

func extractTarGz(gzipStream io.Reader, destDir string) error {
	uncompressedStream, err := gzip.NewReader(gzipStream)
	if err != nil {
		return err
	}
	defer uncompressedStream.Close()

	tarReader := tar.NewReader(uncompressedStream)

	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}

		target := filepath.Join(destDir, header.Name)
		if !strings.HasPrefix(target, filepath.Clean(destDir)+string(filepath.Separator)) {
			continue
		}

		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			outFile, err := os.OpenFile(target, os.O_CREATE|os.O_RDWR|os.O_TRUNC, header.FileInfo().Mode())
			if err != nil {
				return err
			}
			if _, err := io.Copy(outFile, tarReader); err != nil {
				outFile.Close()
				return err
			}
			outFile.Close()
		}
	}
	return nil
}

func isArchiveSourceURL(sourceURL string) bool {
	lower := strings.ToLower(sourceURL)
	return strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz") || strings.HasSuffix(lower, ".tar")
}

func downloadAndExtractSourceArchive(sourceURL, destDir string) error {
	resp, err := http.Get(sourceURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("source download failed with status %s", resp.Status)
	}

	tempFile, err := os.CreateTemp("", "aluminium-source-*.tar.gz")
	if err != nil {
		return err
	}
	tempPath := tempFile.Name()
	defer os.Remove(tempPath)
	defer tempFile.Close()

	if _, err := io.Copy(tempFile, resp.Body); err != nil {
		return err
	}
	if _, err := tempFile.Seek(0, 0); err != nil {
		return err
	}

	file, err := os.Open(tempPath)
	if err != nil {
		return err
	}
	defer file.Close()

	return extractTarGz(file, destDir)
}

func prepareSourceWorkspace(sourceURL, workspaceDir string, verbose bool, onLine func(string)) (string, error) {
	if isArchiveSourceURL(sourceURL) {
		if err := downloadAndExtractSourceArchive(sourceURL, workspaceDir); err != nil {
			return "", err
		}
		entries, err := os.ReadDir(workspaceDir)
		if err != nil {
			return "", err
		}
		if len(entries) == 1 && entries[0].IsDir() {
			return filepath.Join(workspaceDir, entries[0].Name()), nil
		}
		return workspaceDir, nil
	}

	cmd := exec.Command("git", "clone", sourceURL, workspaceDir)
	cmd.Env = aluminiumEnvironment()
	if err := streamCommand(cmd, verbose, onLine); err != nil {
		return "", err
	}
	return workspaceDir, nil
}

type buildProgress struct {
	steps         []string
	statuses      []string
	logs          []string
	lastRenderRows int
	tty           bool
}

func newBuildProgress() *buildProgress {
	return &buildProgress{
		steps:    []string{"Pulling source code", "Build package", "Install package"},
		statuses: []string{" ", " ", " "},
		tty:      term.IsTerminal(int(os.Stdout.Fd())),
	}
}

func (p *buildProgress) render() {
	const innerWidth = 68
	lines := []string{
		p.style("+------------------------------------------------------------------+", "36"),
		p.style(p.panelLine("Source build", innerWidth), "1;36"),
		p.panelLine("", innerWidth),
	}
	for index, step := range p.steps {
		statusColor := map[string]string{"x": "32", ".": "33", "!": "31", " ": "90"}[p.statuses[index]]
		lines = append(lines, p.style(p.panelLine(fmt.Sprintf("[%s] %s", p.statuses[index], step), innerWidth), statusColor))
	}
	lines = append(lines,
		p.panelLine("", innerWidth),
		p.style(p.panelLine("Latest logs (last 5 lines)", innerWidth), "1;36"),
	)
	for index := 0; index < 5; index++ {
		line := ""
		if index < len(p.logs) {
			line = p.logs[index]
		}
		lines = append(lines, p.panelLine(line, innerWidth))
	}
	lines = append(lines, p.style("+------------------------------------------------------------------+", "36"))

	if p.tty && p.lastRenderRows > 0 {
		fmt.Printf("\033[%dA\033[J", p.lastRenderRows)
	}
	fmt.Println(strings.Join(lines, "\n"))
	p.lastRenderRows = len(lines)
}

func (p *buildProgress) style(value, code string) string {
	if !p.tty {
		return value
	}
	return "\033[" + code + "m" + value + "\033[0m"
}

func (p *buildProgress) panelLine(content string, width int) string {
	content = strings.ReplaceAll(strings.ReplaceAll(content, "\r", ""), "\n", " ")
	if len(content) > width-2 {
		content = content[:width-5] + "..."
	}
	return fmt.Sprintf("| %-*s |", width-2, content)
}

func (p *buildProgress) log(lines []string) {
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			p.logs = append(p.logs, line)
			if len(p.logs) > 5 {
				p.logs = p.logs[len(p.logs)-5:]
			}
		}
	}
	p.render()
}

func (p *buildProgress) show() {
	p.render()
}

func (p *buildProgress) start(index int) {
	p.statuses[index] = "."
	p.render()
}

func (p *buildProgress) complete(index int) {
	p.statuses[index] = "x"
	p.render()
}

func (p *buildProgress) fail(index int) {
	p.statuses[index] = "!"
	p.render()
}

func InstallSinglePackage(node *graph.Node, api *client.APIClient, cfg *config.Config, state *InstalledState, outputDir string, verbose bool, targetOS, targetArch string) error {
	configDir, err := config.GetConfigDir()
	if err != nil {
		return err
	}
	if node.Forge && strings.TrimSpace(outputDir) == "" {
		return fmt.Errorf("forge package %s requires an output directory", node.Name)
	}
	destDir := filepath.Join(configDir, "install", node.Name)
	if node.Forge {
		destDir, err = filepath.Abs(outputDir)
		if err != nil {
			return fmt.Errorf("invalid forge output directory: %w", err)
		}
		if err := os.MkdirAll(destDir, 0755); err != nil {
			return fmt.Errorf("failed to create forge output directory: %w", err)
		}
	}

	if targetOS == "" {
		targetOS = runtime.GOOS
	}
	if targetArch == "" {
		targetArch = runtime.GOARCH
	}

	// Step 1: Try prebuilt
	fmt.Printf("Attempting to download prebuilt binary for %s@%s (%s/%s)...\n", node.Name, node.Version, targetOS, targetArch)
	token := cfg.Servers[node.ServerURL].Token
	stream, err := api.DownloadPrebuilt(node.ServerURL, node.Name, node.Version, targetOS, targetArch, token)
	if err == nil && stream != nil {
		defer stream.Close()
		fmt.Printf("Extracting prebuilt binary to %s...\n", destDir)

		os.RemoveAll(destDir)
		if err := os.MkdirAll(destDir, 0755); err != nil {
			return fmt.Errorf("failed to create install directory: %w", err)
		}

		if err := extractTarGz(stream, destDir); err != nil {
			return fmt.Errorf("failed to extract prebuilt binary: %w", err)
		}
		if err := normalizeExtractedLayout(destDir); err != nil {
			return fmt.Errorf("failed to normalize prebuilt install layout: %w", err)
		}

		state.Packages[node.Name] = InstalledPackage{
			Version: node.Version,
			Server:  node.ServerURL,
			InstallDir: func() string { if node.Forge { return destDir }; return "" }(),
		}
		if err := SaveInstalledState(state); err != nil {
			return err
		}
		if err := RegenerateEnvFile(state); err != nil {
			fmt.Printf("Warning: could not update env file: %v\n", err)
		}
		fmt.Printf("Successfully installed prebuilt package %s@%s.\n", node.Name, node.Version)
		return nil
	}

	// Step 2: Fallback to Build from Source
	fmt.Printf("Prebuilt binary download failed or is not available for %s@%s. (Error: %v)\n", node.Name, node.Version, err)
	if targetOS != runtime.GOOS || targetArch != runtime.GOARCH {
		fmt.Printf("Note: no %s/%s prebuilt available; building from source produces a %s/%s binary.\n", targetOS, targetArch, runtime.GOOS, runtime.GOARCH)
	}
	if node.BuildSetup == nil {
		return fmt.Errorf("no prebuilt binary or build script available for package %s", node.Name)
	}

	proceed, askErr := confirmBuildFromSource(cfg, node.Name)
	if askErr != nil {
		return askErr
	}
	if !proceed {
		return fmt.Errorf("installation aborted by user")
	}

	if err := checkBuildSystem(node.BuildSystem); err != nil {
		return err
	}

	buildDir := filepath.Join(configDir, "build", node.Name)
	os.RemoveAll(buildDir)
	if err := os.MkdirAll(buildDir, 0755); err != nil {
		return fmt.Errorf("failed to create build workspace: %w", err)
	}
	defer os.RemoveAll(buildDir)

	workingDir := buildDir
	progress := newBuildProgress()
	progress.show()
	progress.start(0)
	if node.BuildSetup.SourceCodeURL != "" {
		preparedDir, err := prepareSourceWorkspace(node.BuildSetup.SourceCodeURL, buildDir, verbose, func(line string) { progress.log([]string{line}) })
		if err != nil {
			progress.log([]string{fmt.Sprintf("Warning: failed to prepare source workspace: %v. Proceeding to run build script in workspace.", err)})
		} else {
			workingDir = preparedDir
		}
	}
	progress.complete(0)

	if node.BuildSetup.BuildScript != "" {
		progress.start(1)
		buildScript := configureBuildScript(node.Name, node.BuildSetup.BuildScript)
		err := runScriptWithEnv(buildScript, workingDir, node.Forge, destDir, verbose, func(line string) { progress.log([]string{line}) })
		if err != nil {
			progress.log([]string{fmt.Sprintf("Error: %v", err)})
			progress.fail(1)
			return fmt.Errorf("build failed: %w", err)
		}
		progress.complete(1)
	}

	if node.BuildSetup.InstallScript != "" {
		progress.start(2)
		err := runScriptWithEnv(node.BuildSetup.InstallScript, workingDir, node.Forge, destDir, verbose, func(line string) { progress.log([]string{line}) })
		if err != nil {
			progress.log([]string{fmt.Sprintf("Error: %v", err)})
			progress.fail(2)
			return fmt.Errorf("install failed: %w", err)
		}
		progress.complete(2)
	}

	state.Packages[node.Name] = InstalledPackage{
		Version: node.Version,
		Server:  node.ServerURL,
		InstallDir: func() string { if node.Forge { return destDir }; return "" }(),
	}
	if err := SaveInstalledState(state); err != nil {
		return err
	}
	if err := RegenerateEnvFile(state); err != nil {
		fmt.Printf("Warning: could not update env file: %v\n", err)
	}

	fmt.Printf("Successfully built and installed package %s@%s from source.\n", node.Name, node.Version)
	return nil
}
