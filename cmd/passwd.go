package cmd

import (
	"fmt"
	"os"

	"github.com/bestruirui/octopus/internal/conf"
	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var passwdCmd = &cobra.Command{ // 设置现有用户密码的命令。
	Use:   "passwd [password]",
	Short: "Set user password",
	Args:  cobra.RangeArgs(0, 1),
	RunE: func(cmd *cobra.Command, args []string) error {
		var password string
		if len(args) == 1 {
			password = args[0]
			// 参数形式的密码会留在 shell 历史与进程列表（ps/任务管理器可见），提示改用交互式。
			cmd.PrintErrln("Warning: password passed as a command-line argument; prefer `octopus passwd` (interactive) to keep it out of shell history and process lists.")
		} else {
			var err error
			if password, err = readPasswordInteractive(cmd); err != nil {
				return err
			}
		}
		if password == "" {
			return fmt.Errorf("password must not be empty")
		}
		if err := conf.Load(cfgFile); err != nil {
			return err
		}
		if err := db.InitDB(conf.AppConfig.Database.Type, conf.AppConfig.Database.Path, conf.IsDebug()); err != nil {
			return fmt.Errorf("database init error: %w", err)
		}
		defer db.Close()

		var user model.User // 需要设置密码的现有用户。
		if err := db.GetDB().First(&user).Error; err != nil {
			return fmt.Errorf("failed to load user: %w", err)
		}
		user.Password = password
		if err := user.HashPassword(); err != nil {
			return err
		}
		if err := db.GetDB().Model(&user).Update("password", user.Password).Error; err != nil {
			return fmt.Errorf("failed to update password: %w", err)
		}

		cmd.Println("Password updated. Restart the running server to apply the change.")
		return nil
	},
}

// readPasswordInteractive 不带参数时从终端读取密码（关闭回显），输入两次确认一致。
// stdin 不是终端时直接报错，避免把密码回显到屏幕上。
func readPasswordInteractive(cmd *cobra.Command) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", fmt.Errorf("stdin is not a terminal; pass the password as an argument instead")
	}
	cmd.Print("Enter password: ")
	first, err := term.ReadPassword(fd)
	cmd.Println()
	if err != nil {
		return "", fmt.Errorf("failed to read password: %w", err)
	}
	if len(first) == 0 {
		return "", fmt.Errorf("password must not be empty")
	}
	cmd.Print("Confirm password: ")
	confirm, err := term.ReadPassword(fd)
	cmd.Println()
	if err != nil {
		return "", fmt.Errorf("failed to read password: %w", err)
	}
	if string(confirm) != string(first) {
		return "", fmt.Errorf("passwords do not match")
	}
	return string(first), nil
}

// init 注册密码设置命令及其配置文件参数。
func init() {
	passwdCmd.Flags().StringVar(&cfgFile, "config", "", "config file (default is ./data/config.json)")
	rootCmd.AddCommand(passwdCmd)
}
