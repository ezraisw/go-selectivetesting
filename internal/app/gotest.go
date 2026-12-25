package app

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"unicode"
)

var outMut sync.Mutex

type multiError []error

func (errs multiError) Error() string {
	msgs := make([]string, 0, len(errs))
	for _, err := range errs {
		msgs = append(msgs, err.Error())
	}
	return strings.Join(msgs, "\n")
}

// splitArgs splits args at spaces, except within single or double quotes.
func splitArgs(args string) ([]string, error) {
	var (
		split []string
		arg   strings.Builder
		inArg bool
		quote rune
	)
	for _, r := range args {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			arg.WriteRune(r)
		case r == '\'' || r == '"':
			quote = r
			inArg = true
		case unicode.IsSpace(r):
			if inArg {
				split = append(split, arg.String())
				arg.Reset()
				inArg = false
			}
		default:
			arg.WriteRune(r)
			inArg = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unclosed %c in go test arguments: %s", quote, args)
	}
	if inArg {
		split = append(split, arg.String())
	}
	return split, nil
}

func runTests(moduleDir, args string, parallel int, testedPkgs []*testedPackage) error {
	extraArgs, err := splitArgs(args)
	if err != nil {
		return err
	}

	if parallel < 1 {
		parallel = 1
	}

	var (
		runErrsMut sync.Mutex
		runErrs    multiError
	)

	wg := sync.WaitGroup{}
	qc := make(chan struct{}, parallel)
	for _, testedPkg := range testedPkgs {
		wg.Add(1)
		qc <- struct{}{}

		go func(testedPkg *testedPackage) {
			defer func() {
				<-qc
				wg.Done()
			}()

			cmdArgs := append([]string{"test", testedPkg.PkgPath, "-run", testedPkg.RunRegex}, extraArgs...)
			cmd := exec.Command("go", cmdArgs...)
			cmd.Dir = moduleDir

			stderrBuf := &bytes.Buffer{}
			cmd.Stderr = stderrBuf

			stdoutBuf := &bytes.Buffer{}
			cmd.Stdout = stdoutBuf

			if err := cmd.Run(); err != nil {
				runErrsMut.Lock()
				runErrs = append(runErrs, err)
				runErrsMut.Unlock()

				switch err.(type) {
				case *exec.ExitError:
					break // Do not return and let it print.
				case *exec.Error:
					return
				default:
					return
				}
			}

			outMut.Lock()
			defer outMut.Unlock()

			fmt.Fprintln(os.Stdout, "cmd:", cmd.String())
			_, _ = io.Copy(os.Stderr, stderrBuf)
			_, _ = io.Copy(os.Stdout, stdoutBuf)
		}(testedPkg)
	}
	wg.Wait()

	if len(runErrs) > 0 {
		return runErrs
	}
	return nil
}
