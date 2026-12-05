import 'package:material_ui/material_ui.dart';

/// Plan C "Mission Control" palette (design.md).
class C {
  static const bg = Color(0xFF070D18);
  static const panel = Color(0xFF0C1526);
  static const panel2 = Color(0xFF101C33);
  static const line = Color(0xFF1B2A45);
  static const line2 = Color(0xFF24365A);
  static const ink = Color(0xFFDBE6F5);
  static const dim = Color(0xFF7387A3);
  static const faint = Color(0xFF43566F);
  static const cyan = Color(0xFF22D3EE);
  static const cyanDk = Color(0xFF0A2E38);
  static const magenta = Color(0xFFF471B5);
  static const amber = Color(0xFFFBBF24);
  static const green = Color(0xFF34D399);
  static const red = Color(0xFFFB7185);
  static const blue = Color(0xFF60A5FA);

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
      thickness: WidgetStateProperty.all(9),
      radius: const Radius.circular(5),
      trackColor: WidgetStateProperty.all(const Color(0xFF0A1120)),
      thumbColor: WidgetStateProperty.resolveWith((s) => s.contains(WidgetState.hovered) ? C.cyan : C.line),
      trackBorderColor: WidgetStateProperty.all(const Color(0xFF0A1120)),
    ),
    dividerColor: C.line,
    splashFactory: NoSplash.splashFactory,
  );
}