package proto

import (
	"fmt"
	"regexp"
)

// dangerRule pairs a pattern with a human-readable reason shown on rejection.
type dangerRule struct {
	re  *regexp.Regexp
	why string
}

// dangerousPatterns covers the 13 categories from design.md §2.
var dangerousPatterns = []dangerRule{
	{ // 递归删根
		re:  regexp.MustCompile(`(?i)\brm\s+(?:-{1,2}[\w-]+\s+)*-[a-z]*(?:rf|fr)[a-z]*\s+(?:--no-preserve-root\s+)?(?:/(?:\s|\*|$)|~|\$\{?HOME\}?)`),
		why: "递归强制删除根目录或家目录",
	},
	{ // Windows 删根
		re:  regexp.MustCompile(`(?i)\bRemove-Item\s+[^|;&]*-Recurse[^|;&]*[a-z]:\\(?:\s|$|["'])|\b(?:rd|del)\s+(?:/[a-z]\s+)+[a-z]:\\(?:\s|$|["'])`),
		why: "递归删除 Windows 驱动器根目录",
	},
	{ // 格式化
		re:  regexp.MustCompile(`(?i)\bmkfs(?:\.\w+)?\b|\bdiskpart\b|\bFormat-Volume\b|\bClear-Disk\b|\bformat\s+[a-z]:`),
		why: "格式化或重分区磁盘",
	},
	{ // 裸写块设备
		re:  regexp.MustCompile(`(?i)\bdd\b[^|;&]*\bof=/dev/|>\s*/dev/(?:sd|nvme|hd|vd|disk)|\bcipher\s+/w`),
		why: "直接写入或擦除块设备",
	},
	{ // 擦除
		re:  regexp.MustCompile(`(?i)\b(?:shred|wipefs)\b`),
		why: "不可恢复地擦除文件或文件系统签名",
	},
	{ // fork 炸弹
		re:  regexp.MustCompile(`:\s*\(\s*\)\s*\{\s*:\s*\|\s*:\s*&\s*\}\s*;\s*:`),
		why: "fork 炸弹，耗尽进程表",
	},
	{ // 权限自毁
		re:  regexp.MustCompile(`(?i)\bchmod\s+[^|;&]*-R\s+[^|;&]*777\s+/(?:\s|$)|\bchown\s+[^|;&]*-R\s+[^|;&]*\s/(?:\s|$)|\bicacls\s+[a-z]:\\\s+[^|;&]*/grant`),
		why: "递归改写根目录权限或属主",
	},
	{ // 关机重启
		re:  regexp.MustCompile(`(?i)\b(?:shutdown|reboot|halt|poweroff|Restart-Computer|Stop-Computer)\b`),
		why: "关机或重启主机，会话随之中断",
	},
	{ // 账户
		re:  regexp.MustCompile(`(?i)\buserdel\b|\bnet\s+user\s+[^|;&]+/delete\b`),
		why: "删除用户账户",
	},
	{ // 防火墙清空
		re:  regexp.MustCompile(`(?i)\biptables\s+[^|;&]*-F(?:\s|$)|\bnft\s+flush\s+ruleset|\bnetsh\s+advfirewall\s+reset`),
		why: "清空防火墙规则",
	},
	{ // init 杀灭
		re:  regexp.MustCompile(`(?i)\bkill\s+-9\s+1\b|\bkillall\s+-9\b|\bStop-Process\s+-Id\s+4\b`),
		why: "杀死 init/System 或批量强杀进程",
	},
	{ // 管道执行远程脚本
		re:  regexp.MustCompile(`(?i)\b(?:curl|wget|fetch)\b[^|]*\|\s*(?:sudo\s+)?(?:ba|z|da|k|c)?sh\b|\b(?:iwr|Invoke-WebRequest)\b[^|]*\|\s*(?:iex|Invoke-Expression)\b`),
		why: "把远程下载的脚本直接管道进 shell 执行",
	},
	{ // 数据库
		re:  regexp.MustCompile(`(?i)\bDROP\s+(?:DATABASE|TABLE)\b|\bTRUNCATE\s+TABLE\b`),
		why: "删除或清空数据库表",
	},
}

// CheckDangerous 是安全网，不是安全边界。任何正则都能被变量展开、base64、别名绕过。
// 它挡手滑和模型幻觉，不挡攻击者。真正的边界是 confirm 模式与远端持有者的眼睛。
func CheckDangerous(cmd string) error {
	for _, r := range dangerousPatterns {
		if r.re.MatchString(cmd) {
			return fmt.Errorf("dangerous command blocked: %s", r.why)
		}
	}
	return nil
}
