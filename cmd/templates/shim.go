package main

import (
	"encoding/xml"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/mattn/go-isatty"
)

type Shim struct {
	Name    string
	Image   string
	Url     string
	Workdir string
	CapAdd  []string
	Env     []string
	Volumes []string
	Ports   string
	User    string
	Stdout  io.Writer
	Stderr  io.Writer
}

// UpdateInfo matches the structure of your remote XML file
type UpdateInfo struct {
	XMLName     xml.Name `xml:"update"`
	Version     string   `xml:"version"`
	ReleaseDate string   `xml:"releaseDate"`
	DownloadURL string   `xml:"url"`
	Notes       string   `xml:"notes"`
}

func (shim *Shim) Update(exeName string, currentVersion string, feedURL string) error {
	if feedURL == "" {
		return nil
	}

	update, available, err := checkForUpdates(feedURL, currentVersion)
	if err != nil {
		fmt.Println("Update check error:", err)
		return nil
	}

	downloadURL := fmt.Sprintf("%s/%s", update.DownloadURL, exeName)

	if available {
		fmt.Printf("New version %s available!\nDownload at: %s\n", update.Version, downloadURL)
	}

	return err
}

func (shim *Shim) Exists() bool {
	cmd := shim.docker("inspect", shim.Image)
	cmd.Stdout = nil
	cmd.Stderr = nil
	return cmd.Run() == nil
}

func (shim *Shim) Pull() error {
	fmt.Printf("Pulling image %s...\n", shim.Image)
	return shim.docker("pull", shim.Image).Run()
}

func (shim *Shim) Load(file io.Reader) error {
	fmt.Printf("Loading image: %s\n", shim.Image)
	cmd := shim.docker("load")

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}

	err = cmd.Start()
	if err != nil {
		return err
	}

	_, err = io.Copy(stdin, file)
	if err != nil {
		return err
	}

	err = stdin.Close()
	if err != nil {
		return err
	}

	return cmd.Wait()
}

func (shim *Shim) Exec(containerArgs []string) error {
	fmt.Printf("Starging...\n")
	cmd := shim.docker()
	if cmd.Err != nil {
		return cmd.Err
	}

	args, err := shim.assembleRunArgs()
	if err != nil {
		return err
	}

	args = append([]string{cmd.Path}, args...)
	args = append(args, containerArgs...)
	return syscall.Exec(cmd.Path, args, os.Environ())
}

func (shim *Shim) docker(arg ...string) *exec.Cmd {
	name := os.Getenv("DOCKER")
	if name == "" {
		name = "docker"
	}

	cmd := exec.Command(name, arg...)
	cmd.Stdout = shim.Stdout
	cmd.Stderr = shim.Stderr
	return cmd
}

func (shim *Shim) assembleRunArgs() ([]string, error) {
	args := []string{"run", "--rm"}

	if isatty.IsTerminal(os.Stdout.Fd()) {
		args = append(args, "-it")
	}

	if shim.Name != "" {
		args = append(args, "--name", fmt.Sprintf("%s_run_%d", shim.Name, rand.Int31()))
	}

	for _, cap := range shim.CapAdd {
		args = append(args, "--cap-add", cap)
	}

	for _, env := range shim.Env {
		args = append(args, "-e", env)
	}

	for _, volume := range shim.Volumes {
		expanded, _, err := expandStrict(volume)

		if err != nil {
			args = append(args, "-v", volume)
		} else {
			args = append(args, "-v", expanded)
		}
	}

	port := strings.SplitN(shim.Ports, ":", 2)
	if shim.Ports != "" && !isPortListening(port[0]) {
		args = append(args, "-p", shim.Ports)
	}

	if shim.User != "" {
		args = append(args, "-u", shim.User)
	}

	if shim.Workdir != "" {
		cwd, err := os.Getwd()
		if err != nil {
			return nil, err
		}

		args = append(args, "-w", shim.Workdir)
		args = append(args, "-v", fmt.Sprintf("%s:%s", cwd, shim.Workdir))
	}

	return append(args, shim.Image), nil
}

func isPortListening(port string) bool {
	address := net.JoinHostPort("127.0.0.1", port)
	conn, err := net.DialTimeout("tcp", address, 500*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func expandStrict(input string) (string, []string, error) {
	var detected []string
	var missing []string

	result := os.Expand(input, func(key string) string {
		detected = append(detected, key)

		// os.LookupEnv distinguishes between an unset variable and an empty one
		val, exists := os.LookupEnv(key)
		if !exists {
			missing = append(missing, key)
			return ""
		}
		return val
	})

	if len(missing) > 0 {
		return result, detected, fmt.Errorf("missing environment variables: %v", missing)
	}
	return result, detected, nil
}

func checkForUpdates(feedURL, currentVersion string) (*UpdateInfo, bool, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(feedURL)
	if err != nil {
		return nil, false, fmt.Errorf("failed to fetch update XML: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, false, fmt.Errorf("failed to read response: %w", err)
	}

	var info UpdateInfo
	if err := xml.Unmarshal(body, &info); err != nil {
		return nil, false, fmt.Errorf("failed to parse XML: %w", err)
	}

	// Simple string comparison; use a semver library for complex versioning
	hasUpdate := info.Version != "" && info.Version != currentVersion
	return &info, hasUpdate, nil
}
