package ffcedit

import (
	"fmt"
	"io"
	"os"
)

// CheckMain is `wwfc -ffco-check FILE -catalog PATH`: prints "OK <rows>" (exit 0) when the console would apply the
// overlay, else "REFUSED: <reason>" (exit 1); usage / unreadable input = exit 2.
func CheckMain(file, catalog string, out io.Writer) int {
	if file == "" || catalog == "" {
		fmt.Fprintln(out, "usage: wwfc -ffco-check FILE -catalog PATH")
		return 2
	}
	c, err := LoadCatalog(catalog)
	if err != nil {
		fmt.Fprintln(out, "error:", err)
		return 2
	}
	b, err := os.ReadFile(file)
	if err != nil {
		fmt.Fprintln(out, "error:", err)
		return 2
	}
	n, rerr := c.CheckFile(b)
	if rerr != nil {
		fmt.Fprintln(out, "REFUSED:", rerr.Error())
		return 1
	}
	fmt.Fprintln(out, "OK", n)
	return 0
}
