import 'package:flutter_test/flutter_test.dart';
import 'package:tether_desktop_gui/services/single_instance.dart';

/// 覆盖 D-01：单实例端口按 `TETHER_HOME` 派生，未设置 / 空串时保持历史固定端口。
void main() {
  const homeA = r'W:\QoderCN\tether-desktop-show\home';
  const homeB = r'C:\Users\Administrator\.tether';

  test('legacy symbol still exposes the historical port', () {
    expect(SingleInstance.port, 47821);
  });

  test('no TETHER_HOME keeps the historical port', () {
    expect(SingleInstance.portForHome(null), 47821);
  });

  test('empty TETHER_HOME keeps the historical port', () {
    expect(SingleInstance.portForHome(''), 47821);
  });

  test('same home always derives the same port (deterministic)', () {
    expect(SingleInstance.portForHome(homeA), SingleInstance.portForHome(homeA));
    expect(SingleInstance.portForHome(homeA), isNot(47821));
  });

  test('two different homes derive different ports', () {
    expect(SingleInstance.portForHome(homeA), isNot(SingleInstance.portForHome(homeB)));
  });

  test('derived ports never equal the default and stay in the intended range', () {
    final homes = <String>[
      homeA,
      homeB,
      '/tmp/tether-a',
      '/tmp/tether-b',
      'x',
      'y',
      r'\\?\C:\Users\Administrator\.tether\agents\1',
      'D:/isolated/home',
      'a',
      'b',
      'c',
      'd',
      'e',
      'f',
      'g',
      'h',
    ];
    for (final h in homes) {
      final p = SingleInstance.portForHome(h);
      expect(p, isNot(47821), reason: 'home=$h must not collide with the default port');
      expect(p, greaterThan(SingleInstance.port), reason: 'home=$h');
      expect(p, lessThanOrEqualTo(SingleInstance.port + SingleInstance.derivedSpan),
          reason: 'home=$h');
    }
  });

  test('port derivation is case/format sensitive only by exact string', () {
    // 同一路径写法不同即视为不同 home（保持纯字符串确定性，不做规范化）。
    expect(SingleInstance.portForHome(r'C:\Users\A\.tether'),
        isNot(SingleInstance.portForHome(r'c:\users\a\.tether')));
  });

  test('homeFrom: dart-define wins over the process environment', () {
    expect(
      SingleInstance.homeFrom(define: 'from-define', environment: {'TETHER_HOME': 'from-env'}),
      'from-define',
    );
  });

  test('homeFrom: environment is used when the define is empty', () {
    expect(
      SingleInstance.homeFrom(define: '', environment: {'TETHER_HOME': 'from-env'}),
      'from-env',
    );
  });

  test('homeFrom: unset / empty / missing all resolve to null', () {
    expect(SingleInstance.homeFrom(define: '', environment: const {}), isNull);
    expect(SingleInstance.homeFrom(define: '', environment: const {'TETHER_HOME': ''}), isNull);
  });

  test('homeFrom + portForHome compose: isolated home yields a non-default port', () {
    final resolved = SingleInstance.homeFrom(
      define: '',
      environment: const {'TETHER_HOME': homeA},
    );
    expect(SingleInstance.portForHome(resolved), SingleInstance.portForHome(homeA));
    expect(SingleInstance.portForHome(resolved), isNot(SingleInstance.port));
  });

  test('currentPort is the derivation of the resolved home', () {
    expect(SingleInstance.currentPort,
        SingleInstance.portForHome(SingleInstance.homeFrom()));
  });
}
