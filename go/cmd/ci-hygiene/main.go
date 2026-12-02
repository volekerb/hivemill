package main

import (
	"factory/go/internal/citools/hygiene"
	"fmt"
	"os"
)

func main() {
	root := "."
	if len(os.Args) > 2 {
		fmt.Fprintln(os.Stderr, "usage: ci-hygiene [ROOT]")
		os.Exit(2)
	}
	if len(os.Args) == 2 {
		root = os.Args[1]
	}
	hits, err := hygiene.Check(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	for _, hit := range hits {
		fmt.Println(hit)
	}
	if len(hits) > 0 {
		os.Exit(1)
	}
	fmt.Println("hygiene: 0 hits")
}
