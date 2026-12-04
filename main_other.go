//go:build !windows && (!linux || nogui)

package main

import "fmt"

func main() { fmt.Println("Skysparkle runs on Windows.") }
