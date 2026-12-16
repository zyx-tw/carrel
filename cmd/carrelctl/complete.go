package main

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
)

const bashCompletion = `_carrelctl() {
  local IFS=$'\n'
  COMPREPLY=($(carrelctl __complete "${COMP_WORDS[@]:1:COMP_CWORD}" 2>/dev/null))
}
complete -o default -F _carrelctl carrelctl
`

const zshCompletion = `#compdef carrelctl
_carrelctl() {
  local -a words_found
  words_found=(${(f)"$(carrelctl __complete "${(@)words[2,CURRENT]}" 2>/dev/null)"})
  if (( $#words_found )); then compadd -- $words_found; else _files; fi
}
compdef _carrelctl carrelctl
`

const fishCompletion = `complete -c carrelctl -f -a '(carrelctl __complete (commandline -opc)[2..-1] (commandline -ct) 2>/dev/null)'
`

func completion(args []string, out io.Writer) error {
	scripts := map[string]string{"bash": bashCompletion, "zsh": zshCompletion, "fish": fishCompletion}
	if len(args) != 1 || scripts[args[0]] == "" {
		return usagef("usage: carrelctl completion bash|zsh|fish")
	}
	fmt.Fprint(out, scripts[args[0]])
	return nil
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_.:/-]+$`)

// complete prints the words that fit the last one. It reads only what is kept
// on this computer: a key press asks no site.
func complete(words []string, out io.Writer) {
	if len(words) == 0 {
		words = []string{""}
	}
	last := words[len(words)-1]
	found := []string{}
	var tools []tool
	origin := chosenSite()
	if s := os.Getenv("CARREL_SITE"); s != "" {
		origin, _ = siteOrigin(s)
	}
	if path, err := siteFile(origin, ".tools.json"); origin != "" && err == nil {
		_ = readJSON(path, &tools)
	}
	if len(words) == 1 {
		found = []string{"login", "logout", "tools", "sites", "completion", "version", "help"}
		for _, t := range tools {
			found = append(found, t.Name)
		}
	} else {
		switch words[0] {
		case "completion":
			found = []string{"bash", "zsh", "fish"}
		case "sites", "login":
			found, _ = savedSites()
		}
		for _, t := range tools {
			if t.Name != words[0] {
				continue
			}
			before := ""
			if len(words) > 2 {
				before = strings.TrimPrefix(words[len(words)-2], "--")
			}
			if _, p, ok := t.property(before); ok && !strings.HasPrefix(last, "-") && len(p.Enum) > 0 {
				for _, v := range p.Enum {
					found = append(found, fmt.Sprint(v))
				}
				continue
			}
			found = append(found, "--json", "--help")
			for name := range t.InputSchema.Properties {
				found = append(found, "--"+name)
			}
		}
	}
	sort.Strings(found)
	for _, word := range found {
		if strings.HasPrefix(word, last) && plainWord.MatchString(word) {
			fmt.Fprintln(out, word)
		}
	}
}
