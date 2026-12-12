//go:build !unix

package backup

import "os"

func keepOwner(*os.File, string) {}
