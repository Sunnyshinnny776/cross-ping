package channelsetup

import (
	"os"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
)

func prepareHome(home string) error {
	dir, err := paths.OpenPrivateNTFSDir(home, true)
	if err != nil {
		return err
	}
	return dir.Close()
}

func privateFile(f *os.File) bool {
	return paths.CheckPrivate(f, false) == nil
}
