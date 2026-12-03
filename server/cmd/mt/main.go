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
		fmt.Fprintln(os.Stdout, "Usage: mt --version | login [--profile NAME] [--login ID] | profile list|use|dir|remove | issue list|show|create|update | comment | bot list | project list | inbox | approve KEY | rework KEY TEXT | answer KEY TEXT | project repo set|remove | skill | skill install [--dir DIR] | runner register|start|status|install [--profile NAME] | password-hash | vapid-keys\nAny command takes --profile NAME (or MT_PROFILE) to pick a profile; without it a folder rule, then the default profile, decides.\n폴더 규칙은 mt가 어느 프로필로 요청을 보낼지 고르는 데만 쓴다. 프로젝트의 저장소 경로나 봇이 일하는 폴더와는 상관없다.\nIn a run worktree: mt context | log thought|action TEXT | ask TEXT | done --summary TEXT | fail TEXT")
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
