package cli

import (
	"fmt"
	"os"

	"github.com/riveraja/maricap/internal/config"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

func New(version string) *cobra.Command {
	root := &cobra.Command{
		Use:           "maricap",
		Short:         "Анализ нагрузки и ёмкости MariaDB Galera Cluster",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(newInitCommand())
	for _, name := range []string{"discover", "serve", "status", "report", "plan", "apply", "rollback"} {
		root.AddCommand(runtimeCommand(name))
	}
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	return root
}

func newInitCommand() *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Создать пример конфигурации",
		RunE: func(cmd *cobra.Command, _ []string) error {
			body, err := yaml.Marshal(config.Example())
			if err != nil {
				return fmt.Errorf("encode example config: %w", err)
			}
			file, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				return fmt.Errorf("create config: %w", err)
			}
			defer file.Close()
			if _, err := file.Write(body); err != nil {
				return fmt.Errorf("write config: %w", err)
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Конфигурация создана: %s\n", output)
			return nil
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "maricap.yml", "путь к новому YAML")
	return cmd
}

func runtimeCommand(name string) *cobra.Command {
	return &cobra.Command{
		Use:   name,
		Short: commandDescription(name),
		RunE: func(_ *cobra.Command, _ []string) error {
			return fmt.Errorf("command %s is unavailable without runtime", name)
		},
	}
}

func commandDescription(name string) string {
	return map[string]string{
		"discover": "Обнаружить и проверить узлы Galera",
		"serve":    "Запустить длительный сбор метрик",
		"status":   "Показать состояние controller и данных",
		"report":   "Построить рекомендации",
		"plan":     "Создать неизменяемый план изменений",
		"apply":    "Применить подтверждённый план",
		"rollback": "Откатить выполненное применение",
	}[name]
}
