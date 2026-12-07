import 'package:material_ui/material_ui.dart';

import '../state/controller_controller.dart';
import 'controller_rail.dart';
import 'log_view.dart';
import 'session_common.dart';

/// 控制端详情主体：日志左主位 + 状态卡右栏；窄于断点时右栏折到下方。
/// 底部状态条由 [SessionTabsView] 统一渲染，这里不再自带。
class ControllerRunView extends StatelessWidget {
  const ControllerRunView({super.key, required this.controller});
  final ControllerController controller;

  @override
  Widget build(BuildContext context) => ListenableBuilder(
        listenable: controller,
        builder: (context, _) => LayoutBuilder(
          builder: (context, box) {
            if (box.maxWidth < kSessionDetailBreakpoint) {
              return Column(
                children: [
                  Expanded(child: LogView(source: controller)),
                  ControllerRail(controller: controller, compact: true),
                ],
              );
            }
            return Row(
              children: [
                Expanded(child: LogView(source: controller)),
                ControllerRail(controller: controller),
              ],
            );
          },
        ),
      );
}