import 'package:material_ui/material_ui.dart';

import '../agent/models.dart';
import '../state/agent_sessions.dart';
import '../theme.dart';
import 'confirm_bar.dart';
import 'format.dart';
import 'log_view.dart';
import 'rail.dart';

class RunView extends StatelessWidget {
  const RunView({super.key, required this.sessions});
  final AgentSessions sessions;

  @override
  Widget build(BuildContext context) => ListenableBuilder(
        listenable: sessions,
        builder: (context, _) => _body(),
      );

  Widget _body() {
    final c = sessions.current;
    final s = c.state;
    return Column(
      children: [
        if (sessions.elevatedActive) _tabs(),
        Expanded(
          child: LayoutBuilder(
            builder: (context, box) {
              final narrow = box.maxWidth < 640;
              final log = Column(
                children: [
                  if (sessions.onElevatedTab && s.status == SessionStatus.config) _startElevated(),
                  Expanded(child: LogView(source: c, key: ValueKey(sessions.onElevatedTab))),
                  ConfirmBar(controller: c),
                ],
              );
              if (narrow) {
                return Column(
                  children: [
                    Rail(controller: c, compact: true),
                    Expanded(child: log),
                  ],
                );
              }
              return Row(
                children: [
                  Rail(controller: c),
                  Expanded(child: log),
                ],
              );
            },
          ),
        ),
        Container(
          height: 26,
          padding: const EdgeInsets.symmetric(horizontal: 12),
          decoration: const BoxDecoration(
            color: C.panel,
            border: Border(top: BorderSide(color: C.line)),
          ),
          child: Row(
            children: [
              Expanded(
                child: Text(
                  'relay ${s.relay} · agent ${s.agentVersion.isEmpty ? '—' : s.agentVersion}'
                  '${sessions.elevatedActive ? ' · 提权 ${_status(sessions.elevated!.state.status)}' : ''}'
                  ' · 关闭窗口将最小化到托盘',
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: C.monoStyle(size: 11, color: C.faint),
                ),
              ),
              if (s.status == SessionStatus.error && s.errorText.isNotEmpty)
                Text(s.errorText, style: C.monoStyle(size: 11, color: C.red)),
            ],
          ),
        ),
      ],
    );
  }

  Widget _tabs() {
    final e = sessions.elevated!;
    return Container(
      height: 34,
      padding: const EdgeInsets.symmetric(horizontal: 12),
      decoration: const BoxDecoration(
        color: C.panel,
        border: Border(bottom: BorderSide(color: C.line)),
      ),
      child: Row(
        children: [
          _tab('普通会话', sessions.normal.state.status, !sessions.onElevatedTab,
              () => sessions.selectTab(0), const Key('tab-normal')),
          const SizedBox(width: 8),
          _tab('提权会话 · ${e.state.name.isEmpty ? sessions.elevatedName : e.state.name}',
              e.state.status, sessions.onElevatedTab,
              () => sessions.selectTab(1), const Key('tab-elevated')),
        ],
      ),
    );
  }

  Widget _tab(String label, SessionStatus status, bool on, VoidCallback tap, Key key) => GestureDetector(
        key: key,
        onTap: tap,
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 4),
          decoration: BoxDecoration(
            color: on ? C.cyanDk : Colors.transparent,
            border: Border.all(color: on ? C.cyan : C.line2),
            borderRadius: BorderRadius.circular(12),
          ),
          child: Row(
            children: [
              Container(
                  width: 7,
                  height: 7,
                  decoration: BoxDecoration(color: statusColor(status), shape: BoxShape.circle)),
              const SizedBox(width: 6),
              Text(label, style: C.sansStyle(size: 12, color: on ? C.cyan : C.dim)),
            ],
          ),
        ),
      );

  Widget _startElevated() => Container(
        margin: const EdgeInsets.fromLTRB(12, 8, 12, 0),
        padding: const EdgeInsets.all(12),
        decoration: BoxDecoration(
          color: const Color(0xFF2A1F08),
          border: Border.all(color: C.amber),
          borderRadius: BorderRadius.circular(6),
        ),
        child: Row(
          children: [
            Expanded(
              child: Text('提权会话还没启动。启动时系统会弹授权框，由你本人确认。',
                  style: C.sansStyle(size: 12.5, color: C.amber)),
            ),
            const SizedBox(width: 10),
            GestureDetector(
              key: const Key('start-elevated'),
              onTap: sessions.startElevated,
              child: Container(
                padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 7),
                decoration: BoxDecoration(color: C.amber, borderRadius: BorderRadius.circular(5)),
                child: Text('启动提权会话', style: C.sansStyle(size: 12, color: C.bg, w: FontWeight.w600)),
              ),
            ),
          ],
        ),
      );

  String _status(SessionStatus s) => switch (s) {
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
