import 'package:material_ui/material_ui.dart';

import '../agent/models.dart';
import '../state/agent_controller.dart';
import '../theme.dart';
import 'log_view.dart';
import 'rail.dart';

class RunView extends StatelessWidget {
  const RunView({super.key, required this.controller});
  final AgentController controller;

  @override
  Widget build(BuildContext context) => ListenableBuilder(
        listenable: controller,
        builder: (context, _) => _body(),
      );

  Widget _body() {
    final c = controller;
    final s = c.state;
    return Column(
      children: [
        Expanded(
          child: LayoutBuilder(
            builder: (context, box) {
              final narrow = box.maxWidth < 640;
              if (narrow) {
                return Column(
                  children: [
                    Rail(controller: c, compact: true),
                    Expanded(child: LogView(source: c)),
                  ],
                );
              }
              return Row(
                children: [
                  Rail(controller: c),
                  Expanded(child: LogView(source: c)),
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
}
