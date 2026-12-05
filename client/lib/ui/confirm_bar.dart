import 'package:material_ui/material_ui.dart';

import '../state/agent_controller.dart';
import '../theme.dart';

class ConfirmBar extends StatelessWidget {
  const ConfirmBar({super.key, required this.controller});
  final AgentController controller;

  @override
  Widget build(BuildContext context) {
    final c = controller.confirm;
    if (c == null) return const SizedBox.shrink();
    return Container(
      key: const Key('confirm-bar'),
      margin: const EdgeInsets.fromLTRB(12, 8, 12, 8),
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: const Color(0xFF2A1F08),
        border: Border.all(color: C.amber),
        borderRadius: BorderRadius.circular(6),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              const Icon(Icons.warning_amber_rounded, size: 16, color: C.amber),
              const SizedBox(width: 8),
              Text('确认执行', style: C.sansStyle(size: 13, color: C.amber, w: FontWeight.w600)),
              const SizedBox(width: 10),
              Expanded(
                child: Text('client=${c.client}', maxLines: 1, overflow: TextOverflow.ellipsis,
                    style: C.monoStyle(size: 11.5, color: C.dim)),
              ),
              Text('${controller.confirmLeft.inSeconds}s', style: C.monoStyle(size: 12, color: C.amber)),
            ],
          ),
          const SizedBox(height: 8),
          SelectableText(c.cmd, style: C.monoStyle(size: 13, color: C.ink)),
          const SizedBox(height: 10),
          Row(
            mainAxisAlignment: MainAxisAlignment.end,
            children: [
              GestureDetector(
                key: const Key('deny-button'),
                onTap: controller.deny,
                child: Container(
                  padding: const EdgeInsets.symmetric(horizontal: 18, vertical: 7),
                  decoration: BoxDecoration(
                    color: const Color(0xFF2A0F17),
                    border: Border.all(color: C.red),
                    borderRadius: BorderRadius.circular(5),
                  ),
                  child: Text('拒绝 (n)', style: C.sansStyle(size: 12.5, color: C.red)),
                ),
              ),
              const SizedBox(width: 10),
              GestureDetector(
                key: const Key('allow-button'),
                onTap: controller.allow,
                child: Container(
                  padding: const EdgeInsets.symmetric(horizontal: 18, vertical: 7),
                  decoration: BoxDecoration(
                    color: C.green,
                    borderRadius: BorderRadius.circular(5),
                  ),
                  child: Text('允许 (y)', style: C.sansStyle(size: 12.5, color: C.bg, w: FontWeight.w600)),
                ),
              ),
            ],
          ),
        ],
      ),
    );
  }
}
