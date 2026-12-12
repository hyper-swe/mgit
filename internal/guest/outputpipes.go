package guest

import (
	"fmt"
	"io"
	"os/exec"
	"sync"
)

// outputPipes is an exec's stdout and stderr, read by the supervisor itself
// rather than by os/exec, for two reasons. The command is waited for only
// after its output has been drained, so a cancel still reaches it (and its
// process group) when the command has exited but a background child holds the
// pipes: os/exec stops calling Cancel once the command is waited for. And the
// read ends can be closed by a cancel, which is the only way past a
// descendant that left the process group. Refs: HSWE-17.7.3.2.1
type outputPipes struct {
	ends   []io.Closer
	copies []func() error
}

// openOutput wires cmd's stdout and stderr to pipes that copy into the given
// writers. When both are the same writer they share one pipe, so writes to it
// are never concurrent, as os/exec does.
func openOutput(cmd *exec.Cmd, stdout, stderr io.Writer) (*outputPipes, error) {
	p := &outputPipes{}
	if err := p.add(cmd.StdoutPipe, stdout); err != nil {
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	if sameWriter(stdout, stderr) {
		cmd.Stderr = cmd.Stdout
		return p, nil
	}
	if err := p.add(cmd.StderrPipe, stderr); err != nil {
		p.close()
		return nil, fmt.Errorf("stderr pipe: %w", err)
	}
	return p, nil
}

func (p *outputPipes) add(open func() (io.ReadCloser, error), to io.Writer) error {
	r, err := open()
	if err != nil {
		return err
	}
	if to == nil {
		to = io.Discard
	}
	p.ends = append(p.ends, r)
	p.copies = append(p.copies, func() error {
		_, err := io.Copy(to, r)
		_ = r.Close() // a writer that failed must not leave the child blocked on a full pipe
		return err
	})
	return nil
}

// close closes the read ends, which ends the copies. It is safe to call more
// than once and while the copies run.
func (p *outputPipes) close() {
	for _, c := range p.ends {
		_ = c.Close()
	}
}

// run starts cmd, drains its output and then waits for it. It reports what
// cmd.Run would: the command's own failure first, else a failed copy.
func (p *outputPipes) run(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	errs := make([]error, len(p.copies))
	var wg sync.WaitGroup
	for i, c := range p.copies {
		wg.Add(1)
		go func(i int, c func() error) {
			defer wg.Done()
			errs[i] = c()
		}(i, c)
	}
	wg.Wait()
	if err := cmd.Wait(); err != nil {
		return err
	}
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// sameWriter reports whether a and b are one writer. Comparing two values of
// an uncomparable type panics, which means they cannot be shown to be one.
func sameWriter(a, b io.Writer) (same bool) {
	defer func() {
		if recover() != nil {
			same = false
		}
	}()
	return a == b
}
