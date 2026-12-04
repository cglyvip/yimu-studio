// Windows 网页版便携包启动器：复用 sidecar 的本地鉴权，从同一个端口提供页面和接口。
package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

func main() {
	noOpen := flag.Bool("no-open", false, "Start without opening a browser; press Enter to stop")
	flag.Parse()
	if err := run(*noOpen); err != nil {
		fmt.Fprintln(os.Stderr, "Yimu Web could not start:", err)
		if !*noOpen {
			fmt.Fprintln(os.Stderr, "Press Enter to close this window.")
			_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		}
		os.Exit(1)
	}
}

func run(noOpen bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	root := filepath.Dir(exe)
	dataDir := filepath.Join(root, "data")
	webDir := filepath.Join(root, "web")
	bin := filepath.Join(root, "sidecar.exe")
	for _, f := range []string{bin, filepath.Join(dataDir, "data.db"), filepath.Join(webDir, "index.html")} {
		if info, err := os.Stat(f); err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("missing %s; extract the entire ZIP before starting", f)
		}
	}

	ln, err := net.Listen("tcp4", "127.0.0.1:5188")
	if err != nil {
		ln, err = net.Listen("tcp4", "127.0.0.1:0")
	}
	if err != nil {
		return err
	}
	addr := ln.Addr().String()
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	origin := "http://" + addr

	var keys [64]byte
	if _, err := rand.Read(keys[:]); err != nil {
		return err
	}
	webToken := hex.EncodeToString(keys[:32])
	cliToken := hex.EncodeToString(keys[32:])
	cmd := exec.Command(bin, "--data-dir", dataDir, "--listen", addr, "--origins", origin,
		"--public-url", origin, "--web-dir", webDir)
	cmd.Dir, cmd.Stderr = root, os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	if err := cmd.Start(); err != nil {
		return err
	}
	ready := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		out := bufio.NewScanner(stdout)
		didSignal := false
		for out.Scan() {
			if !didSignal && strings.TrimSpace(out.Text()) == fmt.Sprintf("READY %d", port) {
				didSignal = true
				ready <- struct{}{}
			}
		}
		done <- cmd.Wait()
	}()
	exited := false
	defer func() {
		_ = stdin.Close() // sidecar 收到 EOF 后停止后台任务并关闭数据库。
		if exited {
			return
		}
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	}()
	if _, err := fmt.Fprintf(stdin, "%s\n%s\n", webToken, cliToken); err != nil {
		return err
	}
	startup := time.NewTimer(60 * time.Second)
	defer startup.Stop()
	select {
	case <-ready:
	case err := <-done:
		exited = true
		return fmt.Errorf("backend exited before it was ready (%v)", err)
	case <-signals:
		return nil
	case <-startup.C:
		return errors.New("backend startup timed out")
	}

	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	req, err := http.NewRequest(http.MethodGet, origin+"/api/v1/ping", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+webToken)
	r, err := client.Do(req)
	if err != nil {
		return err
	}
	_ = r.Body.Close()
	if r.StatusCode != http.StatusOK {
		return fmt.Errorf("local health check returned HTTP %d", r.StatusCode)
	}
	fmt.Println("READY " + origin + "/") // 不输出带令牌的登录地址。
	var enter <-chan struct{}
	if noOpen {
		stop := make(chan struct{})
		enter = stop
		go func() {
			_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
			close(stop)
		}()
	} else if err := openBrowser(origin + "/?token=" + webToken); err != nil {
		return err
	}
	fmt.Println("Keep this window open. Press Ctrl+C to stop Yimu Web.")
	select {
	case <-signals:
		return nil
	case <-enter:
		return nil
	case err := <-done:
		exited = true
		return err
	}
}

func openBrowser(link string) error {
	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	target, err := syscall.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	status, _, _ := syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW").Call(
		0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(target)), 0, 0, 1,
	)
	if status <= 32 {
		return fmt.Errorf("could not open the default browser (Windows code %d); set a default browser and start again", status)
	}
	return nil
}
