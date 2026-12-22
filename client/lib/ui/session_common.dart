import 'package:material_ui/material_ui.dart';

import '../agent/models.dart';
import '../state/session_manager.dart';
import '../theme.dart';
import 'format.dart';

/// 详情区窄于该宽度时右栏折到日志下方（session-tabs-v1 Requirement 3.5）。
const kSessionDetailBreakpoint = 900.0;

/// 右栏状态卡宽度（V1 度量）。
const kSessionRailWidth = 256.0;

/// 身份色：被控端青 `#22D3EE`、控制端蓝 `#60A5FA`（design.md 视觉与交互方向）。
/// 徽标一律配文字，不只靠颜色。
Color roleColor(ClientRole r) => r == ClientRole.agent ? C.cyan : C.blue;

Color roleBg(ClientRole r) => r == ClientRole.agent ? C.cyanBg : C.blueBg;

Color roleBd(ClientRole r) => r == ClientRole.agent ? C.cyanBd : C.blueBd;

String roleLabel(ClientRole r) => r == ClientRole.agent ? '被控端' : '控制端';

/// 状态文字标签（可达性：状态不能只靠颜色点）。
String statusLabel(SessionStatus s) => switch (s) {
  SessionStatus.config => '未启动',
  SessionStatus.starting => '连接中',
  SessionStatus.pairing => '等待配对',
  SessionStatus.retrying => '重连中',
  SessionStatus.paired => '已配对',
  SessionStatus.stopping => '停止中',
  SessionStatus.stopped => '已停止',
  SessionStatus.error => '异常',
};

/// relay 的尾段（次行元信息用）：`tether1:<region>:<apiId>` → `<region>:<apiId>`，
/// URL → 去掉 scheme 后的 `host/path`。
String relayTail(String relay) {
  final t = relay.trim();
  if (t.isEmpty) return '';
  if (t.startsWith('tether1:')) return t.substring('tether1:'.length);
  var s = t;
  final i = s.indexOf('://');
  if (i >= 0) s = s.substring(i + 3);
  s = s.split('/').where((p) => p.isNotEmpty).join('/');
  return s.isEmpty ? t : s;
}

/// 会话显示名：优先用创建时填的名字，控制端回落远端会话名。
String displayName(SessionEntry e) {
  final n = e.name.trim();
  if (n.isNotEmpty) return n;
  final c = e.controller;
  if (c != null && c.state.sessionName.trim().isNotEmpty) {
    return c.state.sessionName.trim();
  }
  return e.isAgent ? '未命名被控端' : '未命名控制端';
}

/// 会话模式徽标文案；控制端在远端回报前显示「由被控端决定」。
String modeBadgeText(SessionEntry e) {
  final long = e.effectiveLong;
  if (long == null) return '由被控端决定';
  if (long) return '长期';
  final left = ttlLeftOf(e);
  if (left != null && left > Duration.zero) return '临时 ${fmtDur(left)}';
  final text = e.isAgent ? e.ttlText.trim() : '';
  return text.isEmpty ? '临时' : '临时 $text';
}

/// 临时会话的剩余时长；长期或远端模式未知时恒为 null。
Duration? ttlLeftOf(SessionEntry e) {
  if (e.effectiveLong != false) return null;
  final a = e.agent;
  if (a != null) return a.ttlLeft;
  final c = e.controller;
  if (c != null) {
    final left = c.ttlLeft;
    if (left > Duration.zero) return left;
  }
  return null;
}

/// 次行元信息：relay 尾段 · sid8 · 运行时长。
String sessionMeta(SessionEntry e) {
  final parts = <String>[];
  final relay = relayTail(e.relay);
  if (relay.isNotEmpty) parts.add(relay);
  if (e.sidShort.isNotEmpty) parts.add(e.sidShort);
  parts.add(e.uptime > Duration.zero ? '运行 ${fmtDur(e.uptime)}' : '未运行');
  return parts.join(' · ');
}

/// 窗口标题 / 托盘 tooltip 的会话摘要：会话数量 + 最严重状态（Requirement 6.5）。
String sessionSummary(SessionManager m) {
  final n = m.sessions.length;
  if (n == 0) return '没有会话';
  return '$n 个会话 · ${statusLabel(m.worstStatus)}';
}

/// relay 限流冷却提示（Requirement 1.8）；没有冷却时返回 null。
String? cooldownText(SessionEntry e) {
  final until = e.cooldownUntil;
  if (until == null) return null;
  final left = until.difference(DateTime.now());
  if (left <= Duration.zero) return null;
  return 'relay 限流 · 冷却 ${fmtDur(left)} 后重试';
}

/// 会话当前是否处于限流冷却中。
bool inCooldown(SessionEntry e) => cooldownText(e) != null;

/// 托盘菜单的一条纯数据（Requirement 1.5 / 6.5）；抽出来是为了能单测，
/// native 菜单项在单测里建不出来。
class TrayEntry {
  const TrayEntry(
    this.label,
    this.action, {
    this.enabled = true,
    this.separatorBefore = false,
  });

  final String label;

  /// `show` / `quit` / `status` / `info:<id>` / `stop:<id>` / `start:<id>`。
  final String action;
  final bool enabled;
  final bool separatorBefore;
}

/// 托盘菜单的全部条目：状态行 + 显示主窗口 + 每条会话（信息行 + 一个动作）+ 退出。
List<TrayEntry> buildTrayEntries(SessionManager m) {
  final out = <TrayEntry>[
    TrayEntry('状态: ${sessionSummary(m)}', 'status', enabled: false),
    const TrayEntry('显示主窗口', 'show', separatorBefore: true),
  ];
  for (final e in m.sessions) {
    final name = displayName(e);
    out.add(
      TrayEntry(
        '${roleLabel(e.role)} $name · ${statusLabel(e.status)}',
        'info:${e.id}',
        enabled: false,
        separatorBefore: out.length == 2,
      ),
    );
    out.add(
      e.live
          ? TrayEntry('${e.isAgent ? '停止' : '断开'} $name', 'stop:${e.id}')
          : TrayEntry('启动 $name', 'start:${e.id}'),
    );
  }
  out.add(const TrayEntry('退出 Tether Desktop', 'quit', separatorBefore: true));
  return out;
}

/// 身份徽标（带文字，不只靠颜色）。
class RoleBadge extends StatelessWidget {
  const RoleBadge({super.key, required this.role});

  final ClientRole role;

  @override
  Widget build(BuildContext context) {
    final color = roleColor(role);
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 1),
      decoration: BoxDecoration(
        color: roleBg(role),
        border: Border.all(color: roleBd(role)),
        borderRadius: BorderRadius.circular(6),
      ),
      child: Text(
        roleLabel(role),
        style: C.monoStyle(size: 10.5, color: color, w: FontWeight.w600),
      ),
    );
  }
}

/// 模式徽标：长期 = 绿色；临时 = 琥珀倒计时；控制端未知 = 灰色说明。
class ModeBadge extends StatelessWidget {
  const ModeBadge({super.key, required this.entry});

  final SessionEntry entry;

  @override
  Widget build(BuildContext context) {
    final long = entry.effectiveLong;
    final color = switch (long) {
      null => C.dim,
      true => C.green,
      false => C.amber,
    };
    return Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        Container(
          width: 6,
          height: 6,
          decoration: BoxDecoration(color: color, shape: BoxShape.circle),
        ),
        const SizedBox(width: 5),
        Text(
          modeBadgeText(entry),
          style: C.monoStyle(size: 11, color: color, w: FontWeight.w600),
        ),
      ],
    );
  }
}

/// 状态点 + 文字标签（可达性：状态必须有文字）。
class StatusTag extends StatelessWidget {
  const StatusTag({super.key, required this.status});

  final SessionStatus status;

  @override
  Widget build(BuildContext context) {
    return Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        Container(
          width: 7,
          height: 7,
          decoration: BoxDecoration(
            color: statusColor(status),
            shape: BoxShape.circle,
          ),
        ),
        const SizedBox(width: 6),
        Text(statusLabel(status), style: C.monoStyle(size: 11.5, color: C.ink)),
      ],
    );
  }
}
