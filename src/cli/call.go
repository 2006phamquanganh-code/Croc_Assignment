package cli

import (
	"errors"
	"github.com/schollz/croc/v11/internal/cli"
)

// Call reuses mquan's stream routing, PAKE, media and terminal chat.
func callCommand() *cli.Command {
	cmd := streamCommand()
	cmd.Name = "call"
	cmd.Usage = "goi video/am thanh hai chieu va chat bang mot ma moi"
	cmd.Description = "A nhin/nghe B, B nhin/nghe A; chat dong thoi trong terminal. Tao: croc call. Tham gia: croc call --join. Dung chung mot ma moi, PAKE va ma hoa stream cua mquan. /quality 480p|720p|1080p doi chat luong rieng cua minh; /camera va /mic bat/tat thiet bi."
	cmd.Action = func(c *cli.Context) error {
		if !c.Bool("two-way") {
			return errors.New("call luon la hai chieu; dung stream neu muon truyen mot chieu")
		}
		return streamSession(c)
	}
	for _, flag := range cmd.Flags {
		if value, ok := flag.(*cli.BoolFlag); ok && (value.Name == "two-way" || value.Name == "mic") {
			value.Value = true
		}
	}
	return cmd
}
