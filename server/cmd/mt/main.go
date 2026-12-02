package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

func main() {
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
	fmt.Fprintln(os.Stderr, "Usage: mt password-hash (reads one line from stdin)")
	if len(os.Args) > 1 && os.Args[1] != "--help" {
		os.Exit(2)
	}
}
