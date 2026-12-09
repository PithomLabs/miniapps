// Package main: Mom n Pop estimator shell (AP1-A-03). Business
// logic, specs, and handlers live in ops/ (importable by the host
// module); this shell only reports the registered contract.
package main

import (
	"fmt"

	"github.com/PithomLabs/miniapps/mom-n-pop/ops"
)

func main() {
	fmt.Println("mom-n-pop:", len(ops.App.Operations()), "operations")
}
