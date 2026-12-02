package main

import (
	"fmt"
	"go/scanner"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	if err := scanFiles(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func scanFiles() error {
	input, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	for name := range strings.SplitSeq(string(input), "\x00") {
		source, err := os.ReadFile(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		file := token.NewFileSet().AddFile(name, -1, len(source))
		var lexer scanner.Scanner
		lexer.Init(file, source, nil, scanner.ScanComments)
		for {
			pos, kind, text := lexer.Scan()
			if kind == token.EOF {
				break
			}
			if kind != token.COMMENT {
				continue
			}
			tail, ok := strings.CutPrefix(strings.TrimLeft(text, "/ "), "nolint")
			if ok && (tail == "" || tail[0] == ':' || tail[0] == ' ') {
				fmt.Printf("%s:%d: remove suppression directive //nolint.\n", name, file.PositionFor(pos, false).Line)
			}
		}
	}
	return nil
}
