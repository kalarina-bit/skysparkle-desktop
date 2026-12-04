//go:build !windows && (!linux || nogui)

package main

// Stubs so the engine can be built and tested on other systems.

func sysEnableDNS(*configStore) error  { return nil }
func sysRestoreDNS(*configStore) error { return nil }
func sysNeedsReapply() bool            { return false }
func sysAdapters() string              { return "" }
func sysSetAutostart(bool) error       { return nil }
func sysOSName() string                { return "test" }
