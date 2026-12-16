package transport

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/markmals/hangar/internal/failure"
)

// sshConn is an ssh process as a net.Conn: what is written goes to its
// standard input, what is read comes from its standard output. When the
// process fails, reads and writes return its classified failure instead of a
// bare EOF or broken pipe, so the HTTP client's error carries why.
type sshConn struct {
	host     string
	cmd      *exec.Cmd
	input    *os.File
	output   *os.File
	stderr   *tailBuffer
	exited   chan struct{}
	classify func(status int, stderr string) error

	closing   atomic.Bool
	closeOnce sync.Once
	failOnce  sync.Once
	failed    error
}

func startSSH(host string, argv []string, classify func(int, string) error) (*sshConn, error) {
	inputReader, input, err := os.Pipe()
	if err != nil {
		return nil, failure.New(failure.Internal, "create a pipe to ssh: %v", err)
	}
	output, outputWriter, err := os.Pipe()
	if err != nil {
		inputReader.Close()
		input.Close()
		return nil, failure.New(failure.Internal, "create a pipe from ssh: %v", err)
	}
	c := &sshConn{
		host:     host,
		cmd:      exec.Command(argv[0], argv[1:]...),
		input:    input,
		output:   output,
		stderr:   &tailBuffer{},
		exited:   make(chan struct{}),
		classify: classify,
	}
	c.cmd.Stdin, c.cmd.Stdout, c.cmd.Stderr = inputReader, outputWriter, c.stderr
	// A ProxyCommand or ControlPersist child may keep ssh's stderr open
	// after ssh itself exits.
	c.cmd.WaitDelay = time.Second
	err = c.cmd.Start()
	inputReader.Close()
	outputWriter.Close()
	if err != nil {
		input.Close()
		output.Close()
		return nil, startFailure(argv[0], err)
	}
	go func() {
		c.cmd.Wait()
		close(c.exited)
	}()
	return c, nil
}

func startFailure(program string, err error) *failure.Error {
	if errors.Is(err, exec.ErrNotFound) {
		return failure.New(failure.PreconditionFailed, "the ssh client %q is not installed", program).
			With("reason", "ssh-missing").
			Suggest("Install OpenSSH's client")
	}
	return failure.New(failure.Internal, "start %s: %v", program, err)
}

func (c *sshConn) Read(p []byte) (int, error) {
	n, err := c.output.Read(p)
	if err != nil {
		err = c.failure(err)
	}
	return n, err
}

func (c *sshConn) Write(p []byte) (int, error) {
	n, err := c.input.Write(p)
	if err != nil {
		err = c.failure(err)
	}
	return n, err
}

// failure turns an I/O error into why ssh failed, once ssh has exited. An
// error of our own making (a deadline, or Close) and a clean exit pass
// through unchanged.
func (c *sshConn) failure(err error) error {
	if c.closing.Load() || errors.Is(err, os.ErrDeadlineExceeded) {
		return err
	}
	<-c.exited
	status := c.cmd.ProcessState.ExitCode()
	if status == 0 {
		return err
	}
	c.failOnce.Do(func() { c.failed = c.classify(status, c.stderr.String()) })
	return c.failed
}

// Close ends the session by ending ssh.
func (c *sshConn) Close() error {
	c.closeOnce.Do(func() {
		c.closing.Store(true)
		c.input.Close()
		c.cmd.Process.Kill()
		c.output.Close()
		<-c.exited
	})
	return nil
}

func (c *sshConn) LocalAddr() net.Addr  { return sshAddr("local") }
func (c *sshConn) RemoteAddr() net.Addr { return sshAddr(c.host) }

func (c *sshConn) SetDeadline(t time.Time) error {
	if err := c.output.SetReadDeadline(t); err != nil {
		return err
	}
	return c.input.SetWriteDeadline(t)
}

func (c *sshConn) SetReadDeadline(t time.Time) error  { return c.output.SetReadDeadline(t) }
func (c *sshConn) SetWriteDeadline(t time.Time) error { return c.input.SetWriteDeadline(t) }

type sshAddr string

func (a sshAddr) Network() string { return "ssh" }
func (a sshAddr) String() string  { return string(a) }

// stderrLimit keeps the end of ssh's diagnostics, where its reason for
// failing is, even when a verbose LogLevel makes them long.
const stderrLimit = 64 << 10

type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if over := len(b.buf) - stderrLimit; over > 0 {
		b.buf = b.buf[over:]
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}
