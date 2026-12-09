import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../agent/models.dart';
import '../state/controller_controller.dart';
import '../theme.dart';
import 'format.dart';
import 'kit.dart';
import 'session_common.dart';

/// 控制端右栏状态卡（V1 / K8）：256px、rail 底、卡片标题行 + 键值两列，
/// skill / context 复制与底部动作撑满卡宽。
class ControllerRail extends StatefulWidget {
  const ControllerRail({
    super.key,
    required this.controller,
    this.compact = false,
  });
  final ControllerController controller;
  final bool compact;

  @override
  State<ControllerRail> createState() => _ControllerRailState();
}

class _ControllerRailState extends State<ControllerRail> {
  bool _copied = false;
  bool _copiedName = false;
  bool _copiedContext = false;
  Timer? _reset;
  Timer? _resetName;
  Timer? _resetContext;

  @override
  void dispose() {
    _reset?.cancel();
    _resetName?.cancel();
    _resetContext?.cancel();
    super.dispose();
  }

  void _copy() {
    widget.controller.copySkillText();
    setState(() => _copied = true);
    _reset?.cancel();
    _reset = Timer(const Duration(seconds: 2), () {
      if (mounted) setState(() => _copied = false);
    });
  }

  void _copyName() {
    widget.controller.copySessionName();
    setState(() => _copiedName = true);
    _resetName?.cancel();
    _resetName = Timer(const Duration(seconds: 2), () {
      if (mounted) setState(() => _copiedName = false);
    });
  }

  void _copyContext() {
    widget.controller.copyContextText();
    setState(() => _copiedContext = true);
    _resetContext?.cancel();
    _resetContext = Timer(const Duration(seconds: 2), () {
      if (mounted) setState(() => _copiedContext = false);
    });
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.controller;
    final s = c.state;
    if (widget.compact) {
      return Container(
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
        decoration: const BoxDecoration(
          color: C.panel,
          border: Border(bottom: BorderSide(color: C.line)),
        ),
        child: Row(
          children: [
            KDot(statusColor(s.status), size: 8),
            const SizedBox(width: 8),
            Text(
              statusLabel(s.status),
              overflow: TextOverflow.ellipsis,
              style: C.monoStyle(size: 12, color: C.ink),
            ),
            const SizedBox(width: 12),
            Flexible(
              child: Text(
                s.sessionName.isEmpty ? '—' : s.sessionName,
                overflow: TextOverflow.ellipsis,
                style: C.monoStyle(size: 14, color: C.blue, w: FontWeight.w600),
              ),
            ),
            const Spacer(),
            KBtn(
              _copied ? '已复制' : 'skill',
              _copy,
              key: const Key('copy-skill'),
            ),
            const SizedBox(width: 6),
            if (c.live)
              KBtn(
                '断开',
                c.disconnect,
                key: const Key('disconnect-button'),
                kind: KBtnKind.danger,
              )
            else if (s.status == SessionStatus.error)
              KBtn(
                '重新连接',
                c.restart,
                key: const Key('rail-repair'),
                kind: KBtnKind.role,
                roleColor: C.blue,
              )
            else
              KBtn(
                s.status == SessionStatus.config ? '建立连接' : '重新连接',
                c.start,
                key: const Key('rail-start'),
                kind: KBtnKind.role,
                roleColor: C.blue,
              ),
          ],
        ),
      );
    }

    return Container(
      width: kSessionRailWidth,
      decoration: const BoxDecoration(
        color: C.rail,
        border: Border(right: BorderSide(color: C.line)),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Expanded(
            child: SingleChildScrollView(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  KCard(
                    title: 'LINK',
                    children: [
                      Row(
                        children: [
                          KDot(statusColor(s.status)),
                          const SizedBox(width: 8),
                          Text(
                            statusLabel(s.status),
                            style: C.sansStyle(size: 13, w: FontWeight.w600),
                          ),
                        ],
                      ),
                      const SizedBox(height: 6),
                      Kv(
                        'relay',
                        s.relay.isEmpty ? '（relay 取自本机配置）' : s.relay,
                        cut: true,
                      ),
                      if (s.remoteState.isNotEmpty) Kv('remote', s.remoteState),
                    ],
                  ),
                  KCard(
                    title: 'SESSION',
                    children: [
                      Row(
                        children: [
                          Flexible(
                            child: GestureDetector(
                              onTap: _copyName,
                              child: Text(
                                s.sessionName.isEmpty ? '未建立' : s.sessionName,
                                key: const Key('session-name'),
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                                style: C.monoStyle(
                                  size: 15,
                                  color: C.blue,
                                  w: FontWeight.w600,
                                ),
                              ),
                            ),
                          ),
                          const SizedBox(width: 6),
                          KBtn(
                            _copiedName ? '已复制' : '复制',
                            _copyName,
                            key: const Key('copy-session-name'),
                          ),
                        ],
                      ),
                      const SizedBox(height: 6),
                      Kv(
                        'sid',
                        s.sid.isEmpty ? '—' : s.sid,
                        cut: true,
                        valueColor: C.ink,
                      ),
                      Kv('host', s.host.isEmpty ? '主机未知' : s.host, cut: true),
                      Kv('系统', '${s.os}/${s.arch} · ${s.mode}', cut: true),
                      if (s.shell.isNotEmpty) Kv('shell', s.shell, cut: true),
                    ],
                  ),
                  KCard(
                    title: 'TTL',
                    children: [
                      Kv(
                        '剩余',
                        s.connectedAt == null
                            ? '未开始'
                            : c.remoteNoExpiry
                            ? '不限'
                            : fmtDur(c.ttlLeft),
                        key: const Key('rail-ttl-left'),
                        valueColor: C.ink,
                      ),
                      Text(
                        '由远端持有者设定',
                        style: C.monoStyle(size: 11, color: C.faint),
                      ),
                    ],
                  ),
                  KCard(
                    title: 'SKILL',
                    children: [
                      Text(
                        '完整操作说明，复制给助手即可使用。',
                        style: C.sansStyle(size: 11.5, color: C.dim),
                      ),
                      const SizedBox(height: 4),
                      KBtn(
                        _copied ? '已复制' : '复制 skill 文本',
                        _copy,
                        key: const Key('copy-skill'),
                        wide: true,
                      ),
                    ],
                  ),
                  KCard(
                    title: 'CONTEXT',
                    children: [
                      Text(
                        '复制上下文给助手即可接管。',
                        maxLines: 1,
                        style: C.sansStyle(size: 11.5, color: C.dim),
                      ),
                      const SizedBox(height: 8),
                      KBtn(
                        _copiedContext ? '已复制' : '复制会话上下文',
                        _copyContext,
                        key: const Key('copy-context'),
                        wide: true,
                      ),
                    ],
                  ),
                  const SizedBox(height: 9),
                ],
              ),
            ),
          ),
          Padding(
            padding: const EdgeInsets.all(10),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                if (c.live)
                  KBtn(
                    '断开连接',
                    c.disconnect,
                    key: const Key('disconnect-button'),
                    kind: KBtnKind.danger,
                    wide: true,
                  )
                else if (s.status == SessionStatus.error)
                  KBtn(
                    '重新连接',
                    c.restart,
                    key: const Key('rail-repair'),
                    kind: KBtnKind.role,
                    roleColor: C.blue,
                    wide: true,
                  )
                else
                  KBtn(
                    s.status == SessionStatus.config ? '建立连接' : '重新连接',
                    c.start,
                    key: const Key('rail-start'),
                    kind: KBtnKind.role,
                    roleColor: C.blue,
                    wide: true,
                  ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}
