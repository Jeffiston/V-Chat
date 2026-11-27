// Command genicon writes the V-Chat icon as PNG and ICO files (used for the
// Windows executable resources and the installer).
package main

import (
	"flag"
	"log"
	"os"

	"github.com/Jeffiston/V-Chat/internal/icon"
)

func main() {
	png := flag.String("png", "", "write a PNG to this path")
	size := flag.Int("size", 256, "PNG size in pixels")
	ico := flag.String("ico", "", "write a Windows .ico to this path")
	flag.Parse()
	if *png != "" {
		if err := os.WriteFile(*png, icon.PNG(*size, false), 0o644); err != nil {
			log.Fatal(err)
		}
	}
	if *ico != "" {
		if err := os.WriteFile(*ico, icon.ICO(false), 0o644); err != nil {
			log.Fatal(err)
		}
	}
}
