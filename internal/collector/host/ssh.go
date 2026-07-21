package host

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

type SSHOptions struct {
	Address        string
	User           string
	Password       string
	PrivateKeyPath string
	KnownHostsPath string
	Timeout        time.Duration
}

type SSHRunner struct {
	address string
	timeout time.Duration
	config  *ssh.ClientConfig
	mu      sync.Mutex
	client  *ssh.Client
}

func NewSSHRunner(options SSHOptions) (*SSHRunner, error) {
	if options.Address == "" || options.User == "" {
		return nil, fmt.Errorf("SSH address and user are required")
	}
	if options.KnownHostsPath == "" {
		return nil, fmt.Errorf("SSH known_hosts path is required")
	}
	hostKeyCallback, err := knownhosts.New(options.KnownHostsPath)
	if err != nil {
		return nil, fmt.Errorf("load SSH known_hosts: %w", err)
	}
	var auth []ssh.AuthMethod
	if options.Password != "" {
		auth = append(auth, ssh.Password(options.Password))
	}
	if options.PrivateKeyPath != "" {
		body, err := os.ReadFile(options.PrivateKeyPath)
		if err != nil {
			return nil, fmt.Errorf("read SSH private key: %w", err)
		}
		signer, err := ssh.ParsePrivateKey(body)
		if err != nil {
			return nil, fmt.Errorf("parse SSH private key: %w", err)
		}
		auth = append(auth, ssh.PublicKeys(signer))
	}
	if len(auth) == 0 {
		return nil, fmt.Errorf("SSH authentication requires password or private key")
	}
	if options.Timeout <= 0 {
		options.Timeout = 10 * time.Second
	}
	return &SSHRunner{
		address: options.Address,
		timeout: options.Timeout,
		config: &ssh.ClientConfig{
			User:            options.User,
			Auth:            auth,
			HostKeyCallback: hostKeyCallback,
			Timeout:         options.Timeout,
		},
	}, nil
}

func (r *SSHRunner) Run(ctx context.Context, command string) ([]byte, error) {
	client, err := r.connection(ctx)
	if err != nil {
		return nil, err
	}
	session, err := client.NewSession()
	if err != nil {
		r.dropConnection()
		return nil, fmt.Errorf("create SSH session: %w", err)
	}
	defer session.Close()
	type result struct {
		body []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		body, err := session.CombinedOutput(command)
		done <- result{body: body, err: err}
	}()
	select {
	case <-ctx.Done():
		_ = session.Close()
		return nil, ctx.Err()
	case output := <-done:
		if output.err != nil {
			return output.body, fmt.Errorf("remote command failed: %w", output.err)
		}
		return output.body, nil
	}
}

func (r *SSHRunner) connection(ctx context.Context) (*ssh.Client, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client != nil {
		return r.client, nil
	}
	dialer := net.Dialer{Timeout: r.timeout}
	connection, err := dialer.DialContext(ctx, "tcp", r.address)
	if err != nil {
		return nil, fmt.Errorf("dial SSH: %w", err)
	}
	sshConnection, channels, requests, err := ssh.NewClientConn(connection, r.address, r.config)
	if err != nil {
		_ = connection.Close()
		return nil, fmt.Errorf("SSH handshake: %w", err)
	}
	r.client = ssh.NewClient(sshConnection, channels, requests)
	return r.client, nil
}

func (r *SSHRunner) dropConnection() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client != nil {
		_ = r.client.Close()
		r.client = nil
	}
}

func (r *SSHRunner) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client == nil {
		return nil
	}
	err := r.client.Close()
	r.client = nil
	if err != nil && !errors.Is(err, net.ErrClosed) {
		return err
	}
	return nil
}
