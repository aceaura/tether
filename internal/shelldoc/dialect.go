// Package shelldoc holds the client-side static dialect table (design §5.4,
// requirement 4A.7). It is NOT uploaded with the capabilities manifest, so
// it can evolve independently of the remote agent version.
package shelldoc

import (
	"fmt"
	"strings"

	"github.com/aceaura/tether/internal/caps"
)

// Dialect describes how to write command lines for one shell family.
type Dialect struct {
	Family      caps.Family
	Chain       string // sequential AND (short-circuit)
	ChainOr     string // sequential OR (short-circuit)
	Sequence    string // unconditional sequencing
	EnvRef      string
	SetEnv      string
	ExitCodeVar string
	NullDevice  string
	PathSep     string
	ListSep     string
	QuoteNote   string
	Heredoc     bool
	Notes       []string
}

// dialects is the static table, one row per family (design §5.4).
var dialects = []Dialect{
	{
		Family:      caps.FamilyPOSIX,
		Chain:       "&&",
		ChainOr:     "||",
		Sequence:    ";",
		EnvRef:      "$VAR",
		SetEnv:      "export VAR=value",
		ExitCodeVar: "$?",
		NullDevice:  "/dev/null",
		PathSep:     "/",
		ListSep:     ":",
		QuoteNote:   "单引号保字面；双引号展开 $ 与反引号；反斜杠转义",
		Heredoc:     true,
		Notes:       []string{"bash/zsh/sh/dash/ash/ksh/mksh 同族；dash/ash 无 bash 专有语法（数组、[[ ]]）"},
	},
	{
		Family: caps.FamilyPowerShell,
		// 5.1 has no pipeline chain operators; 7+ does (requirement 4A.4).
		Chain:       `";"（5.1）/ "&&"（7+）`,
		ChainOr:     `"-or"（5.1）/ "||"（7+）`,
		Sequence:    ";",
		EnvRef:      "$env:VAR",
		SetEnv:      "$env:VAR = 'value'",
		ExitCodeVar: "$LASTEXITCODE",
		NullDevice:  "$null",
		PathSep:     `\`,
		ListSep:     ";",
		QuoteNote:   "单引号保字面；双引号展开 $var；反引号 ` 是转义符",
		Heredoc:     false,
		Notes: []string{
			"无 heredoc，用 here-string @'...'@ / @\"...\"@",
			"5.1 串接用 ; 加 if ($LASTEXITCODE -eq 0) 判断上一步成败",
		},
	},
	{
		Family:      caps.FamilyCmd,
		Chain:       "&&",
		ChainOr:     "||",
		Sequence:    "&",
		EnvRef:      "%VAR%",
		SetEnv:      "set VAR=value",
		ExitCodeVar: "%ERRORLEVEL%",
		NullDevice:  "NUL",
		PathSep:     `\`,
		ListSep:     ";",
		QuoteNote:   "双引号包参数；^ 转义元字符；批处理内 % 写作 %%",
		Heredoc:     false,
		Notes:       []string{"既非 POSIX 也非 PowerShell；%ERRORLEVEL% 在括号块内需延迟展开"},
	},
	{
		Family:      caps.FamilyFish,
		Chain:       "; and",
		ChainOr:     "; or",
		Sequence:    ";",
		EnvRef:      "$VAR",
		SetEnv:      "set -x VAR value",
		ExitCodeVar: "$status",
		NullDevice:  "/dev/null",
		PathSep:     "/",
		ListSep:     ":",
		QuoteNote:   "单/双引号；双引号内展开 $var；反斜杠转义有限",
		Heredoc:     false,
		Notes: []string{
			"非 POSIX：赋值用 set，命令替换用 (...)（3.4+ 也支持 $() 与 &&/||）",
			"无 heredoc",
		},
	},
	{
		Family:      caps.FamilyNu,
		Chain:       ";",
		ChainOr:     "", // nu has no short-circuit OR operator
		Sequence:    ";",
		EnvRef:      "$env.VAR",
		SetEnv:      "$env.VAR = 'value'",
		ExitCodeVar: "$env.LAST_EXIT_CODE",
		NullDevice:  "/dev/null",
		PathSep:     "/",
		ListSep:     ";",
		QuoteNote:   "单/双引号；字符串插值 $\"...($expr)...\"；外部命令可加 ^ 前缀",
		Heredoc:     false,
		Notes:       []string{"非 POSIX：管道传结构化数据而非文本；无短路或串接符"},
	},
	{
		Family:      caps.FamilyBusybox,
		Chain:       "&&",
		ChainOr:     "||",
		Sequence:    ";",
		EnvRef:      "$VAR",
		SetEnv:      "export VAR=value",
		ExitCodeVar: "$?",
		NullDevice:  "/dev/null",
		PathSep:     "/",
		ListSep:     ":",
		QuoteNote:   "同 POSIX：单引号保字面；双引号展开 $",
		Heredoc:     true, // limited ash-style support, see Notes
		Notes:       []string{"ash 方言：heredoc 支持有限；避免 bash 专有语法（数组、[[ ]]、mapfile）"},
	},
	{
		Family:      caps.FamilyCsh,
		Chain:       "&&",
		ChainOr:     "||",
		Sequence:    ";",
		EnvRef:      "$VAR",
		SetEnv:      "setenv VAR value",
		ExitCodeVar: "$status",
		NullDevice:  "/dev/null",
		PathSep:     "/",
		ListSep:     ":",
		QuoteNote:   "单/双引号；! 触发历史展开需转义；双引号内 $ 仍展开",
		Heredoc:     false,
		Notes:       []string{"非 POSIX：赋值用 set/setenv，退出码是 $status 而非 $?，语法与 sh 差异大"},
	},
}

// familyOrder fixes the rendering order of the table.
var familyOrder = []caps.Family{
	caps.FamilyPOSIX, caps.FamilyPowerShell, caps.FamilyCmd,
	caps.FamilyFish, caps.FamilyNu, caps.FamilyBusybox, caps.FamilyCsh,
}

// For returns the dialect for a family; unknown families return false.
func For(f caps.Family) (Dialect, bool) {
	for _, d := range dialects {
		if d.Family == f {
			return d, true
		}
	}
	return Dialect{}, false
}

// Render prints a human-readable dialect table covering only the families
// actually present on the remote (used by `tether-control info --shells`).
func Render(shells []caps.Shell) string {
	present := map[caps.Family][]caps.Shell{}
	var unknown []caps.Shell
	for _, s := range shells {
		if _, ok := For(s.Family); !ok {
			unknown = append(unknown, s)
			continue
		}
		present[s.Family] = append(present[s.Family], s)
	}
	var b strings.Builder
	b.WriteString("shell 方言表（仅远端实际存在的 family）\n")
	for _, f := range familyOrder {
		ss := present[f]
		if len(ss) == 0 {
			continue
		}
		d, _ := For(f)
		names := make([]string, 0, len(ss))
		for _, s := range ss {
			names = append(names, s.Name)
		}
		fmt.Fprintf(&b, "\n[%s] shells: %s\n", f, strings.Join(names, ", "))
		fmt.Fprintf(&b, "  串接(且): %s  串接(或): %s  顺序: %s\n", d.Chain, orDash(d.ChainOr), d.Sequence)
		fmt.Fprintf(&b, "  环境变量: %s  设置: %s\n", d.EnvRef, d.SetEnv)
		fmt.Fprintf(&b, "  退出码: %s  空设备: %s\n", d.ExitCodeVar, d.NullDevice)
		fmt.Fprintf(&b, "  路径分隔: %s  列表分隔: %s\n", d.PathSep, d.ListSep)
		fmt.Fprintf(&b, "  引号: %s\n", d.QuoteNote)
		fmt.Fprintf(&b, "  heredoc: %s\n", yesNo(d.Heredoc))
		for _, n := range d.Notes {
			fmt.Fprintf(&b, "  注意: %s\n", n)
		}
		for _, s := range ss {
			for _, n := range VersionNotes(s) {
				fmt.Fprintf(&b, "  版本提示(%s): %s\n", s.Name, n)
			}
		}
	}
	for _, s := range unknown {
		fmt.Fprintf(&b, "\n[%s] %s: 未知方言，先用 --shell 显式指定并小步验证，不要猜测语法\n", s.Family, s.Name)
	}
	return b.String()
}

func orDash(s string) string {
	if s == "" {
		return "——"
	}
	return s
}

func yesNo(v bool) string {
	if v {
		return "支持"
	}
	return "不支持"
}

// VersionNotes returns version-trap hints for a shell (requirement 4A.4).
// Unknown families get an explicit "do not guess" hint instead of guesses.
func VersionNotes(s caps.Shell) []string {
	if _, ok := For(s.Family); !ok {
		return []string{"未知方言：先用 --shell 显式指定并小步验证，不要猜测语法"}
	}
	isBash := s.Name == "bash" || strings.HasPrefix(s.Name, "bash-")
	switch {
	case s.Family == caps.FamilyPOSIX && isBash && s.Major <= 3:
		return []string{
			"bash 3.x（如 macOS 自带 3.2）没有关联数组 declare -A、没有 ${var^^} 大小写转换、没有 mapfile；需要这些请改用 zsh 或 brew 安装的 bash 5",
		}
	case s.Family == caps.FamilyPowerShell && s.Major <= 5:
		return []string{
			"Windows PowerShell 5.1 没有 &&/|| 管道链操作符（用 ; 加 if ($LASTEXITCODE -eq 0)）、没有 ConvertFrom-Json -AsHashtable、没有三元运算符；需要这些请改用 pwsh 7+",
		}
	case s.Family == caps.FamilyFish || s.Family == caps.FamilyCsh:
		return []string{
			"非 POSIX 方言：语法与 POSIX 不兼容，现成命令片段大概率跑不通；除非用户明确要求，改用 recommended 的那个 shell",
		}
	case s.Family == caps.FamilyNu:
		return []string{
			"非 POSIX 方言：管道传结构化对象而非文本，现成命令片段需改写；除非用户明确要求，改用 recommended 的那个 shell",
		}
	}
	return nil
}
