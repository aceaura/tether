import 'package:material_ui/material_ui.dart';

import '../state/controller_controller.dart';
import '../theme.dart';
import 'controller_rail.dart';
import 'log_view.dart';

class ControllerRunView extends StatelessWidget {
  const ControllerRunView({super.key, required this.controller});
  final ControllerController controller;

  @override
  Widget build(BuildContext context) {
    final s = controller.state;
    return Column(
      children: [
        Expanded(
          child: LayoutBuilder(
            builder: (context, box) {
              final narrow = box.maxWidth < 640;
              if (narrow) {
                return Column(
                  children: [
                    ControllerRail(controller: controller, compact: true),
                    Expanded(child: LogView(source: controller)),
                  ],
                );
              }
              return Row(
                children: [
                  ControllerRail(controller: controller),
                  Expanded(child: LogView(source: controller)),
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
                  'relay ${s.relay.isEmpty ? '（本机配置）' : s.relay} · 实际操作请用 tether-control CLI · 关闭窗口将最小化到托盘',
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: C.monoStyle(size: 11, color: C.faint),
                ),
              ),
              if (s.status.name == 'error' && s.errorText.isNotEmpty)
                Text(s.errorText, style: C.monoStyle(size: 11, color: C.red)),
            ],
          ),
        ),
      ],
    );
  }
}
