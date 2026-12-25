package main

import (
	"crs/internal/pluginkit"
	"flag"
	"fmt"
	"os"
)

func main() {
	inputFlags := pluginkit.RegisterInputFlags()
	flag.Parse()

	in, err := inputFlags()
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		os.Exit(1)
	}

	if in.Owner != "" {
		fmt.Printf("Owner: %s\n", in.Owner)
	}
	if in.Repo != "" {
		fmt.Printf("Repo: %s\n", in.Repo)
	}
	if in.Number != 0 {
		fmt.Printf("Number: %d\n", in.Number)
	}
	// The server always passes --call-type, so a plugin can tell an automatic
	// run apart from one a reviewer asked for.
	fmt.Printf("Call Type: %s\n", in.CallType)
	if in.Branch != "" {
		fmt.Printf("Branch: %s\n", in.Branch)
	}
	if in.Diff != "" {
		fmt.Printf("Diff Content Length: %d\n", len(in.Diff))
	}
	if in.Comments != "" {
		fmt.Printf("Comments Content Length: %d\n", len(in.Comments))
	}
	if in.Headers != "" {
		fmt.Printf("Headers Content Length: %d\n", len(in.Headers))
	}
}
