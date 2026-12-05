import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:tether_desktop_gui/theme.dart';
import 'package:tether_desktop_gui/ui/toast.dart';

void main() {
  testWidgets('toast shows a new error, closes on ✕, and expires after 3s', (tester) async {
    await tester.binding.setSurfaceSize(const Size(900, 600));
    final source = ValueNotifier<String?>(null);
    addTearDown(source.dispose);

    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(
        body: Stack(
          children: [
            const SizedBox.expand(),
            Positioned(
              right: 16,
              bottom: 16,
              child: ErrorToast(
                source: source,
                error: () => source.value,
                clear: () => source.value = null,
              ),
            ),
          ],
        ),
      ),
    ));
    expect(find.byKey(const Key('toast-message')), findsNothing);

    source.value = 'relay 地址不能为空';
    await tester.pump();
    expect(find.text('relay 地址不能为空'), findsOneWidget);

    await tester.tap(find.byKey(const Key('toast-close')));
    await tester.pump();
    expect(find.byKey(const Key('toast-message')), findsNothing);
    expect(source.value, isNull);

    source.value = 'relay 地址不能为空';
    await tester.pump();
    expect(find.byKey(const Key('toast-message')), findsOneWidget);

    await tester.pump(const Duration(seconds: 3));
    expect(find.byKey(const Key('toast-message')), findsNothing);
    expect(source.value, isNull);
  });
}
