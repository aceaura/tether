import 'dart:io';

import 'package:material_ui/material_ui.dart';
import 'package:window_manager/window_manager.dart';

import '../theme.dart';

/// Custom title bar for Windows/Linux; macOS keeps its native bar.
class TitleBar extends StatelessWidget {
  const TitleBar({
    super.key,
    required this.onClose,
    required this.onMinimize,
    required this.onMaximize,
    this.center,
  });

  final VoidCallback onClose;
  final VoidCallback onMinimize;
  final VoidCallback onMaximize;

  /// 标题栏中间的插槽（两页切换：「会话」/「新建」）。
  final Widget? center;

  @override
  Widget build(BuildContext context) {
    if (Platform.isMacOS) return const SizedBox.shrink();
    return DragToMoveArea(
      child: Container(
        height: 34,
        decoration: const BoxDecoration(
          color: C.panel,
          border: Border(bottom: BorderSide(color: C.line)),
        ),
        child: Row(
          children: [
            const SizedBox(width: 12),
            Image.asset('assets/tray/logo.png', width: 18, height: 18),
            const SizedBox(width: 8),
            Text('Tether Desktop', style: C.sansStyle(size: 12, color: C.dim)),
            Expanded(child: Center(child: center ?? const SizedBox.shrink())),
            _btn('─', onMinimize, hover: C.line2),
            _btn('□', onMaximize, hover: C.line2),
            _btn('✕', onClose, hover: C.red),
          ],
        ),
      ),
    );
  }

  Widget _btn(String glyph, VoidCallback onTap, {required Color hover}) {
    return MouseRegion(
      cursor: SystemMouseCursors.basic,
      child: GestureDetector(
        onTap: onTap,
        child: Container(
          width: 44,
          height: 33,
          alignment: Alignment.center,
          color: Colors.transparent,
          child: Text(glyph, style: C.sansStyle(size: 12, color: C.dim)),
        ),
      ),
    );
  }
}
