import 'dart:async';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../agent/models.dart';
import '../state/agent_controller.dart';
import '../theme.dart';
import 'format.dart';
import 'kit.dart';
import 'session_common.dart';

/// 被控端右栏状态卡（V1 / K8）：256px、rail 底、卡片标题行 + 键值两列，
/// 底部动作撑满卡宽（主操作实心 / 危险红底）。
class Rail extends StatefulWidget {
  const Rail({super.key, required this.controller, this.compact = false});
  final AgentController controller;
  final bool compact;

  @override
  State<Rail> createState() => _RailState();
}

class _RailState extends State<Rail> {
  bool _copied = false;
  Timer? _reset;

  @override
  void dispose() {
    _reset?.cancel();
    super.dispose();
  }

  void _copy() {
    final code = widget.controller.state.pairCode;
    if (code.isEmpty) return;
    Clipboard.setData(ClipboardData(text: code));
    setState(() => _copied = true);
    _reset?.cancel();
    _reset = Timer(const Duration(seconds: 2), () {
      if (mounted) setState(() => _copied = false);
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
                s.pairCode.isEmpty ? '—' : s.pairCode,
                overflow: TextOverflow.ellipsis,
                style: C.monoStyle(size: 14, color: C.cyan, w: FontWeight.w600),
              ),
            ),
            const SizedBox(width: 8),
            Text(
              fmtDur(c.pairLeft),
              style: C.monoStyle(size: 11.5, color: C.dim),
            ),
            const Spacer(),
            KBtn(_copied ? '已复制' : '复制', _copy, key: const Key('copy-pair')),
            const SizedBox(width: 6),
            if (c.live)
              KBtn(
                '停止',
                c.stop,
                key: const Key('stop-button'),
                kind: KBtnKind.danger,
              )
            else if (s.status == SessionStatus.error)
              KBtn(
                '重新连接',
                c.restart,
                key: const Key('rail-repair'),
                kind: KBtnKind.role,
              )
            else
              KBtn(
                s.status == SessionStatus.config ? '建立连接' : '重新连接',
                c.start,
                key: const Key('rail-start'),
                kind: KBtnKind.role,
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
                      Kv('relay', s.relay, cut: true),
                      Kv('mode', s.mode),
                      Kv(
                        '权限',
                        s.elevated ? '管理员/root' : '普通用户',
                        key: const Key('rail-privilege'),
                        valueColor: s.elevated ? C.amber : C.dim,
                      ),
                    ],
                  ),
                  KCard(
                    title: 'PAIR',
                    children: [
                      Text(
                        s.pairCode.isEmpty ? '—' : s.pairCode,
                        key: const Key('pair-code'),
                        style: C.monoStyle(
                          size: 19,
                          color: C.cyan,
                          w: FontWeight.w600,
                        ),
                      ),
                      const SizedBox(height: 6),
                      Row(
                        children: [
                          Text(
                            s.pairCode.isEmpty
                                ? '等待生成'
                                : '有效 ${fmtDur(c.pairLeft)}',
                            style: C.monoStyle(size: 11.5, color: C.dim),
                          ),
                          const Spacer(),
                          KBtn(
                            _copied ? '已复制' : '复制',
                            _copy,
                            key: const Key('copy-pair'),
                          ),
                        ],
                      ),
                    ],
                  ),
                  KCard(
                    title: 'SESSION',
                    children: [
                      Kv(
                        'sid',
                        s.sid.isEmpty ? '未建立' : s.sid,
                        cut: true,
                        valueColor: C.ink,
                      ),
                      Kv('↑', fmtBytes(s.outBytes), valueColor: C.green),
                      Kv('↓', '${fmtBytes(s.inBytes)}（估算）', valueColor: C.blue),
                    ],
                  ),
                  KCard(
                    title: 'TTL',
                    children: [
                      Kv(
                        '剩余',
                        s.startedAt == null ? '未开始' : fmtDur(c.ttlLeft),
                        key: const Key('rail-ttl-left'),
                        valueColor: C.ink,
                      ),
                      Kv('空闲', fmtDur(c.idleLeft)),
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
                    '停止会话',
                    c.stop,
                    key: const Key('stop-button'),
                    kind: KBtnKind.danger,
                    wide: true,
                  )
                else if (s.status == SessionStatus.error)
                  KBtn(
                    '重新连接',
                    c.restart,
                    key: const Key('rail-repair'),
                    kind: KBtnKind.role,
                    wide: true,
                  )
                else
                  KBtn(
                    s.status == SessionStatus.config ? '建立连接' : '重新连接',
                    c.start,
                    key: const Key('rail-start'),
                    kind: KBtnKind.role,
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
