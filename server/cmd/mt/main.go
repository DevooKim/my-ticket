package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"my-ticket/server/internal/push"
	"my-ticket/server/internal/version"
)

func main() {
	// Before any config or state is read, so it works on a machine that is not set up.
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Println("mt", version.Current())
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "password-hash" {
		password, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil {
			fmt.Fprintln(os.Stderr, "read password:", err)
			os.Exit(1)
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(strings.TrimSuffix(strings.TrimSuffix(password, "\n"), "\r")), bcrypt.DefaultCost)
		if err != nil {
			fmt.Fprintln(os.Stderr, "hash password:", err)
			os.Exit(1)
		}
		fmt.Println(string(hash))
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "vapid-keys" {
		public, private, err := push.GenerateKeys()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("MT_VAPID_PUBLIC=%s\nMT_VAPID_PRIVATE=%s\n", public, private)
		return
	}
	if len(os.Args) == 1 || len(os.Args) == 2 && os.Args[1] == "--help" {
		fmt.Fprintln(os.Stdout, "Usage: mt --version | login [--workspace NAME] [--login ID] | workspace list|use|dir|remove | issue list|show|create|update | comment | bot list | project list | inbox | approve KEY | rework KEY TEXT | answer KEY TEXT | project repo set|remove | skill | skill install [--dir DIR] | runner register|start|status|install [--workspace NAME] [--tool NAME] [--sessions shared|separate] | open TERMINAL | password-hash | vapid-keys\nBoard commands take --workspace NAME (or MT_WORKSPACE) to pick a workspace; without it a folder rule, then the default workspace, decides.\n"+folderRuleNote+"\nIn a run worktree: mt context | log thought|action TEXT | ask TEXT | done --summary TEXT | fail TEXT")
		return
	}
	c, err := newCLI()
	if err == nil {
		err = c.run(context.Background(), os.Args[1:])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, strings.ReplaceAll(err.Error(), "\n", " "))
		os.Exit(1)
	}
}
