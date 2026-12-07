import 'package:material_ui/material_ui.dart';

import '../state/agent_controller.dart';
import 'log_view.dart';
import 'rail.dart';
import 'session_common.dart';

/// 被控端详情主体：日志左主位 + 状态卡右栏；窄于断点时右栏折到下方。
/// 底部状态条由 [SessionTabsView] 统一渲染，这里不再自带。
class RunView extends StatelessWidget {
  const RunView({super.key, required this.controller});
  final AgentController controller;

  @override
  Widget build(BuildContext context) => ListenableBuilder(
        listenable: controller,
        builder: (context, _) => LayoutBuilder(
          builder: (context, box) {
            if (box.maxWidth < kSessionDetailBreakpoint) {
              return Column(
                children: [
                  Expanded(child: LogView(source: controller)),
                  Rail(controller: controller, compact: true),
                ],
              );
            }
            return Row(
              children: [
                Expanded(child: LogView(source: controller)),
                Rail(controller: controller),
              ],
            );
          },
        ),
      );
}