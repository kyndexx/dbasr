package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"online_asr_go/sami"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, "usage: decode_frames <frame.bin|glob>...\n")
		os.Exit(2)
	}
	var files []string
	for _, arg := range os.Args[1:] {
		m, err := filepath.Glob(arg)
		if err == nil && len(m) > 0 {
			files = append(files, m...)
			continue
		}
		files = append(files, arg)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	for _, fn := range files {
		b, err := os.ReadFile(fn)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", fn, err)
			continue
		}
		fr, err := sami.Decode(b)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", fn, err)
			continue
		}
		fmt.Printf("\n# %s\n", fn)
		_ = enc.Encode(fr)
	}
}
