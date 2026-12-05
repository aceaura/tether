import 'dart:async';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../agent/models.dart';
import '../state/agent_controller.dart';
import '../theme.dart';
import 'format.dart';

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
            Container(width: 8, height: 8, decoration: BoxDecoration(color: statusColor(s.status), shape: BoxShape.circle)),
            const SizedBox(width: 8),
            Text(s.status.name,
                overflow: TextOverflow.ellipsis, style: C.monoStyle(size: 12, color: C.ink)),
            const SizedBox(width: 12),
            Flexible(
              child: Text(s.pairCode.isEmpty ? '—' : s.pairCode,
                  overflow: TextOverflow.ellipsis,
                  style: C.monoStyle(size: 14, color: C.cyan, w: FontWeight.w600)),
            ),
            const SizedBox(width: 8),
            Text(fmtDur(c.pairLeft), style: C.monoStyle(size: 11.5, color: C.dim)),
            const Spacer(),
            _btn('复制', _copy, key: const Key('copy-pair')),
            const SizedBox(width: 6),
            _btn('停止', c.stop, key: const Key('stop-button')),
            const SizedBox(width: 6),
            _btn('重启', c.restart, key: const Key('restart-button')),
            if (!c.live) ...[
              const SizedBox(width: 6),
              _btn('配置', c.backToConfig, key: const Key('config-button')),
            ],
          ],
        ),
      );
    }

    return Container(
      width: 230,
      decoration: const BoxDecoration(
        color: C.panel,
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
                  _card('LINK', Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  Container(
                      width: 8,
                      height: 8,
                      decoration: BoxDecoration(color: statusColor(s.status), shape: BoxShape.circle)),
                  const SizedBox(width: 8),
                  Text(statusText(s.status), style: C.sansStyle(size: 13, w: FontWeight.w600)),
                ],
              ),
              const SizedBox(height: 6),
              Text(s.relay, maxLines: 2, overflow: TextOverflow.ellipsis, style: C.monoStyle(size: 11.5, color: C.dim)),
              const SizedBox(height: 4),
              Text('mode ${s.mode} · policy ${s.policy}', style: C.monoStyle(size: 11.5, color: C.dim)),
              const SizedBox(height: 4),
              Text(s.elevated ? '权限 管理员/root' : '权限 普通用户',
                  key: const Key('rail-privilege'), style: C.monoStyle(size: 11.5, color: s.elevated ? C.amber : C.dim)),
            ],
          )),
          _card('PAIR', Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(s.pairCode.isEmpty ? '—' : s.pairCode,
                  key: const Key('pair-code'),
                  style: C.monoStyle(size: 21, color: C.cyan, w: FontWeight.w600)),
              const SizedBox(height: 4),
              Row(
                children: [
                  Text(s.pairCode.isEmpty ? '等待生成' : '有效 ${fmtDur(c.pairLeft)}',
                      style: C.monoStyle(size: 11.5, color: C.dim)),
                  const Spacer(),
                  _btn(_copied ? '已复制' : '复制', _copy, key: const Key('copy-pair')),
                ],
              ),
            ],
          )),
          _card('SESSION', Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(s.sid.isEmpty ? '未建立' : s.sid, maxLines: 1, overflow: TextOverflow.ellipsis,
                  style: C.monoStyle(size: 11.5, color: C.ink)),
              const SizedBox(height: 6),
              Text('↑ ${fmtBytes(s.outBytes)}', style: C.monoStyle(size: 11.5, color: C.green)),
              Text('↓ ${fmtBytes(s.inBytes)}（估算）', style: C.monoStyle(size: 11.5, color: C.blue)),
            ],
          )),
          _card('TTL', Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text('剩余 ${fmtDur(c.ttlLeft)}', style: C.monoStyle(size: 12.5, color: C.ink)),
              const SizedBox(height: 4),
              Text('空闲 ${fmtDur(c.idleLeft)}', style: C.monoStyle(size: 11.5, color: C.dim)),
            ],
          )),
                ],
              ),
            ),
          ),
          Padding(
            padding: const EdgeInsets.all(12),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                _btn('停止会话', c.stop, key: const Key('stop-button'), danger: true),
                const SizedBox(height: 8),
                _btn('重启会话', c.restart, key: const Key('restart-button')),
                if (!c.live) ...[
                  const SizedBox(height: 8),
                  _btn('返回配置', c.backToConfig, key: const Key('config-button')),
                ],
              ],
            ),
          ),
        ],
      ),
    );
  }

  Widget _card(String title, Widget child) => Container(
        margin: const EdgeInsets.fromLTRB(12, 12, 12, 0),
        padding: const EdgeInsets.all(12),
        decoration: BoxDecoration(
          color: C.panel2,
          border: Border.all(color: C.line),
          borderRadius: BorderRadius.circular(6),
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(title, style: C.monoStyle(size: 10.5, color: C.faint, w: FontWeight.w600)),
            const SizedBox(height: 8),
            child,
          ],
        ),
      );

  Widget _btn(String label, VoidCallback onTap, {Key? key, bool danger = false}) => GestureDetector(
        key: key,
        onTap: onTap,
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 7),
          alignment: Alignment.center,
          decoration: BoxDecoration(
            color: danger ? const Color(0xFF2A0F17) : C.panel,
            border: Border.all(color: danger ? C.red : C.line2),
            borderRadius: BorderRadius.circular(5),
          ),
          child: Text(label, style: C.sansStyle(size: 12, color: danger ? C.red : C.ink)),
        ),
      );

  String statusText(SessionStatus s) => switch (s) {
        SessionStatus.config => '未启动',
        SessionStatus.starting => '连接中',
        SessionStatus.pairing => '等待配对',
        SessionStatus.retrying => '重连中',
        SessionStatus.paired => '已配对',
        SessionStatus.stopping => '停止中',
        SessionStatus.stopped => '已停止',
        SessionStatus.error => '异常',
      };
}
