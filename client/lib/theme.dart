import 'package:material_ui/material_ui.dart';

/// V1 / K8 提亮档配色（session-tabs-v1 design.md；设计稿 session-k8-variants.html）。
/// 无投影、无发光；描边与次要文字比旧档提亮一级。
class C {
  static const bg = Color(0xFF080D16);
  static const panel = Color(0xFF0E1725);
  static const panel2 = Color(0xFF152238);
  static const rail = Color(0xFF0B1320);
  static const line = Color(0xFF2A3C5A);
  static const line2 = Color(0xFF3B5177);
  static const hover = Color(0xFF16233A);
  static const tagBg = Color(0xFF1A2740);
  static const ink = Color(0xFFEEF4FC);
  static const dim = Color(0xFFA8B8CE);
  static const faint = Color(0xFF7E90AA);

  static const cyan = Color(0xFF22D3EE);
  static const cyanBg = Color(0xFF0B3542);
  static const cyanBd = Color(0xFF1C6B7E);
  static const blue = Color(0xFF7CB0FF);
  static const blueBg = Color(0xFF132848);
  static const blueBd = Color(0xFF2E5490);
  static const green = Color(0xFF3DDC97);
  static const amber = Color(0xFFFFC53D);
  static const amberBg = Color(0xFF33280C);
  static const amberBd = Color(0xFF6A5418);
  static const red = Color(0xFFFF7A8A);
  static const redBg = Color(0xFF331320);
  static const redBd = Color(0xFF6E2434);
  static const magenta = Color(0xFFFF8FC7);
  static const magentaBg = Color(0xFF33143A);

  /// 实心身份色按钮上的深色字。
  static const onAccent = Color(0xFF04222A);

  static const mono = 'Cascadia Code';
  static const monoFallback = ['JetBrains Mono', 'Consolas', 'monospace'];
  static const sans = 'Segoe UI';
  static const sansFallback = ['Microsoft YaHei', 'system-ui', 'sans-serif'];

  static TextStyle monoStyle({double size = 12.5, Color color = ink, FontWeight w = FontWeight.w400}) =>
      TextStyle(fontFamily: mono, fontFamilyFallback: monoFallback, fontSize: size, color: color, fontWeight: w, height: 1.6);

  static TextStyle sansStyle({double size = 13, Color color = ink, FontWeight w = FontWeight.w400}) =>
      TextStyle(fontFamily: sans, fontFamilyFallback: sansFallback, fontSize: size, color: color, fontWeight: w, height: 1.5);
}

ThemeData buildTheme() {
  return ThemeData(
    useMaterial3: true,
    scaffoldBackgroundColor: C.bg,
    colorScheme: const ColorScheme.dark(
      primary: C.cyan,
      secondary: C.magenta,
      surface: C.panel,
      error: C.red,
    ),
    scrollbarTheme: ScrollbarThemeData(
      thickness: WidgetStateProperty.all(8),
      radius: const Radius.circular(4),
      trackColor: WidgetStateProperty.all(C.rail),
      thumbColor: WidgetStateProperty.resolveWith((s) => s.contains(WidgetState.hovered) ? C.cyan : C.line2),
      trackBorderColor: WidgetStateProperty.all(C.rail),
    ),
    dividerColor: C.line,
    splashFactory: NoSplash.splashFactory,
  );
}