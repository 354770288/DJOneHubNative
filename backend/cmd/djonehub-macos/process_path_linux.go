package main

import (
	"fmt"
	"os"
)

func darwinProcessPath(pid int) (string, error) { return os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)) }
