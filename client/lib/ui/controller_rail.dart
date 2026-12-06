import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../agent/models.dart';
import '../state/controller_controller.dart';
import '../theme.dart';
import 'format.dart';

class ControllerRail extends StatefulWidget {
  const ControllerRail({super.key, required this.controller, this.compact = false});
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
            Container(
                width: 8,
                height: 8,
                decoration: BoxDecoration(color: statusColor(s.status), shape: BoxShape.circle)),
            const SizedBox(width: 8),
            Text(statusText(s.status),
                overflow: TextOverflow.ellipsis, style: C.monoStyle(size: 12, color: C.ink)),
            const SizedBox(width: 12),
            Flexible(
              child: Text(s.sessionName.isEmpty ? '—' : s.sessionName,
                  overflow: TextOverflow.ellipsis,
                  style: C.monoStyle(size: 14, color: C.blue, w: FontWeight.w600)),
            ),
            const Spacer(),
            _btn(_copied ? '已复制' : 'skill', _copy, key: const Key('copy-skill')),
            const SizedBox(width: 6),
            _btn('断开', c.disconnect, key: const Key('disconnect-button'), danger: true),
            if (!c.live) ...[
              const SizedBox(width: 6),
              _btn('配置', c.backToConfig, key: const Key('controller-config-button')),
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
                              decoration:
                                  BoxDecoration(color: statusColor(s.status), shape: BoxShape.circle)),
                          const SizedBox(width: 8),
                          Text(statusText(s.status), style: C.sansStyle(size: 13, w: FontWeight.w600)),
                        ],
                      ),
                      const SizedBox(height: 6),
                      Text(s.relay.isEmpty ? '（relay 取自本机配置）' : s.relay,
                          maxLines: 2,
                          overflow: TextOverflow.ellipsis,
                          style: C.monoStyle(size: 11.5, color: C.dim)),
                      if (s.remoteState.isNotEmpty) ...[
                        const SizedBox(height: 4),
                        Text('remote ${s.remoteState}', style: C.monoStyle(size: 11.5, color: C.dim)),
                      ],
                    ],
                  )),
                  _card('SESSION', Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Row(
                        children: [
                          Flexible(
                            child: GestureDetector(
                              onTap: _copyName,
                              child: Text(s.sessionName.isEmpty ? '未建立' : s.sessionName,
                                  key: const Key('session-name'),
                                  maxLines: 1,
                                  overflow: TextOverflow.ellipsis,
                                  style: C.monoStyle(size: 15, color: C.blue, w: FontWeight.w600)),
                            ),
                          ),
                          const SizedBox(width: 6),
                          _miniBtn(_copiedName ? '已复制' : '复制', _copyName,
                              key: const Key('copy-session-name')),
                        ],
                      ),
                      const SizedBox(height: 4),
                      Text(s.sid.isEmpty ? '—' : s.sid,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: C.monoStyle(size: 11.5, color: C.ink)),
                      const SizedBox(height: 6),
                      Text(s.host.isEmpty ? '主机未知' : s.host,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: C.monoStyle(size: 11.5, color: C.dim)),
                      Text('${s.os}/${s.arch} · ${s.mode}',
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: C.monoStyle(size: 11.5, color: C.dim)),
                      if (s.shell.isNotEmpty)
                        Text('shell ${s.shell}', style: C.monoStyle(size: 11.5, color: C.dim)),
                    ],
                  )),
                  _card('TTL', Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text('剩余 ${fmtDur(Duration(seconds: s.ttlLeftSec))}',
                          style: C.monoStyle(size: 12.5, color: C.ink)),
                      const SizedBox(height: 4),
                      Text('由远端持有者设定', style: C.monoStyle(size: 11.5, color: C.dim)),
                    ],
                  )),
                  _card('SKILL', Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text('复制一份名为 tether 的技能文件，让 harness 存成 skills/tether/SKILL.md；'
                          '之后点上面的会话名复制，粘进对话即可指定靶机。',
                          style: C.sansStyle(size: 11.5, color: C.dim)),
                      const SizedBox(height: 8),
                      _btn(_copied ? '已复制' : '复制 skill 文本', _copy, key: const Key('copy-skill')),
                    ],
                  )),
                  _card('CONTEXT', Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text('会话事实 + 一句让 harness 接手这台会话的指令；粘进对话发送即可。',
                          style: C.sansStyle(size: 11.5, color: C.dim)),
                      const SizedBox(height: 8),
                      _btn(_copiedContext ? '已复制' : '复制会话上下文', _copyContext,
                          key: const Key('copy-context')),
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
                _btn('断开连接', c.disconnect, key: const Key('disconnect-button'), danger: true),
                if (!c.live) ...[
                  const SizedBox(height: 8),
                  _btn('返回配置', c.backToConfig, key: const Key('controller-config-button')),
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

  Widget _miniBtn(String label, VoidCallback onTap, {Key? key}) => GestureDetector(
        key: key,
        onTap: onTap,
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
          decoration: BoxDecoration(
            color: C.panel,
            border: Border.all(color: C.line2),
            borderRadius: BorderRadius.circular(4),
          ),
          child: Text(label, style: C.sansStyle(size: 11, color: C.dim)),
        ),
      );

  String statusText(SessionStatus s) => switch (s) {
        SessionStatus.config => '未连接',
        SessionStatus.starting => '连接中',
        SessionStatus.pairing => '握手中',
        SessionStatus.retrying => '重连中',
        SessionStatus.paired => '已连接',
        SessionStatus.stopping => '断开中',
        SessionStatus.stopped => '已断开',
        SessionStatus.error => '异常',
      };
}
