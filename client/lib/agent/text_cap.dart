/// 日志里长文本的显示上限：超过 1K 字符后只留头部，并标出省略了多少字符。
const logTextMaxChars = 1024;

String capLogText(String s, {int max = logTextMaxChars}) {
  final runes = s.runes.toList();
  if (runes.length <= max) return s;
  final head = String.fromCharCodes(runes.take(max));
  return '$head\n… +${runes.length - max} 字符';
}
