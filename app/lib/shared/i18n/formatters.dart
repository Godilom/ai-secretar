// Bilingual RU/EN human-readable labels, status names, and date formatters.

const _statusLabelsRu = {
  'pending': 'Ждёт решения',
  'drafting': 'Пишу черновик…',
  'draft_ready': 'Черновик готов',
  'draft_failed': 'Черновик не вышел',
  'sending': 'Отправляю…',
  'send_unknown': 'Требует проверки',
  'sent': 'Отправлено',
  'rejected': 'Отклонено',
  'skipped': 'Без ответа',
  'spam': 'Спам',
  'confirmed': 'Подтверждено',
  'done': 'Готово',
  'approved': 'Одобрено',
};

const _statusLabelsEn = {
  'pending': 'Needs decision',
  'drafting': 'Drafting…',
  'draft_ready': 'Draft ready',
  'draft_failed': 'Draft failed',
  'sending': 'Sending…',
  'send_unknown': 'Needs verification',
  'sent': 'Sent',
  'rejected': 'Rejected',
  'skipped': 'Skipped',
  'spam': 'Spam',
  'confirmed': 'Confirmed',
  'done': 'Done',
  'approved': 'Approved',
};

String statusLabel(String status, {bool isEn = false}) =>
    (isEn ? _statusLabelsEn : _statusLabelsRu)[status] ?? status;

String humanSyncStatus(String status, {bool isEn = false}) => switch (status) {
  'idle' => isEn ? 'Active' : 'Готов',
  'syncing' => isEn ? 'Syncing…' : 'Синхронизация…',
  'error' => isEn ? 'Sync error' : 'Ошибка',
  'disabled' => isEn ? 'Paused' : 'Приостановлен',
  _ => status,
};

String humanDeliveryStatus(String status, {bool isEn = false}) =>
    switch (status) {
      'pending' => isEn ? 'Pending' : 'Ожидает',
      'delivered' => isEn ? 'Delivered' : 'Доставлено',
      'failed' => isEn ? 'Failed' : 'Ошибка',
      'dead' => isEn ? 'Dead letter' : 'DLQ',
      'ok' => isEn ? 'Success' : 'Успешно',
      'retrying' => isEn ? 'Retrying' : 'Повтор',
      _ => status,
    };

String humanJobKind(String kind, {bool isEn = false}) => switch (kind) {
  'sync' => isEn ? 'Mail sync' : 'Синхронизация почты',
  'analysis' => isEn ? 'AI analysis' : 'ИИ-анализ письма',
  'draft' => isEn ? 'Draft generation' : 'Подготовка черновика',
  'send' => isEn ? 'Send reply' : 'Отправка ответа',
  'calendar_message' =>
    isEn ? 'Add email to calendar' : 'Встреча из письма в календарь',
  'calendar_create' => isEn ? 'Create calendar event' : 'Создание события',
  'calendar_update' => isEn ? 'Update calendar event' : 'Изменение события',
  'calendar_delete' => isEn ? 'Delete calendar event' : 'Удаление события',
  _ => kind,
};

String humanJobStatus(String status, {bool isEn = false}) => switch (status) {
  'pending' => isEn ? 'Queued' : 'Ожидает',
  'running' => isEn ? 'Running' : 'Выполняется',
  'retrying' => isEn ? 'Retrying' : 'Повтор',
  'completed' => isEn ? 'Completed' : 'Завершено',
  'failed' => isEn ? 'Failed' : 'Ошибка',
  'dead' => isEn ? 'Dead letter' : 'DLQ (остановлено)',
  _ => status,
};

String humanErrorCode(String code, {bool isEn = false}) => switch (code) {
  '' => '',
  'ai_unavailable' =>
    isEn
        ? 'Local AI (Ollama) was unreachable. The task retries automatically once Ollama is back.'
        : 'Локальный ИИ (Ollama) недоступен. Задача повторится автоматически после восстановления Ollama.',
  'agent_unavailable' =>
    isEn
        ? 'Draft Agent did not respond in time. Retry or check Agent health in Settings.'
        : 'Сервис агента черновиков не ответил. Повторите попытку или проверьте статус в Настройках.',
  'calendar_unavailable' =>
    isEn
        ? 'Calendar MCP is unavailable. Verify the local calendar service is running.'
        : 'Сервис календаря недоступен. Проверьте, запущен ли локальный Calendar MCP.',
  'calendar_conflict' =>
    isEn
        ? 'Time slot conflicts with another event in your calendar.'
        : 'Выбранное время пересекается с другим событием в вашем календаре.',
  'calendar_outcome_unknown' =>
    isEn
        ? 'Calendar response was lost after sending the request. Check your calendar before retrying.'
        : 'Ответ календаря потерян после отправки запроса. Проверьте календарь перед повтором.',
  'send_unknown' =>
    isEn
        ? 'SMTP dispatch outcome is uncertain. Check your Sent folder before trying again to avoid duplicates.'
        : 'Результат отправки по SMTP неизвестен. Проверьте папку «Отправленные», чтобы не отправить письмо дважды.',
  'lease_expired' =>
    isEn
        ? 'Worker lease expired (e.g. Core restarted mid-task). Safe tasks retry automatically; external writes pause for verification.'
        : 'Истекла аренда воркера (например, при перезапуске Core). Безопасные задачи возобновляются сами; внешние отправки требуют проверки.',
  'cancelled' =>
    isEn
        ? 'Task was cancelled by user or account update.'
        : 'Задача отменена пользователем или обновлением аккаунта.',
  'session_revoked' =>
    isEn
        ? 'Session expired or was revoked during execution.'
        : 'Сессия истекла или была отозвана во время выполнения.',
  'account_changed' =>
    isEn
        ? 'Mail account configuration changed while the task was queued.'
        : 'Конфигурация почтового аккаунта изменилась во время выполнения задачи.',
  'resource_changed' =>
    isEn
        ? 'Email was modified or deleted before completion.'
        : 'Письмо было изменено или удалено до завершения задачи.',
  'draft_invalid' =>
    isEn
        ? 'Generated draft failed safety/quality checks. Try redrafting or write manually.'
        : 'Сгенерированный черновик не прошёл проверку безопасности. Попробуйте переписать или отредактируйте вручную.',
  'sync_disabled' =>
    isEn
        ? 'IMAP synchronization is disabled on Core.'
        : 'Синхронизация IMAP выключена в конфигурации Core.',
  'send_disabled' =>
    isEn
        ? 'SMTP sending is disabled on Core.'
        : 'Отправка SMTP выключена в конфигурации Core.',
  _ => code,
};

// --- Bilingual Date Helpers ---

const _monthsShortRu = [
  'янв',
  'февр',
  'марта',
  'апр',
  'мая',
  'июня',
  'июля',
  'авг',
  'сент',
  'окт',
  'нояб',
  'дек',
];
const _monthsRu = [
  'января',
  'февраля',
  'марта',
  'апреля',
  'мая',
  'июня',
  'июля',
  'августа',
  'сентября',
  'октября',
  'ноября',
  'декабря',
];
const _weekdaysRu = [
  'Понедельник',
  'Вторник',
  'Среда',
  'Четверг',
  'Пятница',
  'Суббота',
  'Воскресенье',
];

const _monthsShortEn = [
  'Jan',
  'Feb',
  'Mar',
  'Apr',
  'May',
  'Jun',
  'Jul',
  'Aug',
  'Sep',
  'Oct',
  'Nov',
  'Dec',
];
const _monthsEn = [
  'January',
  'February',
  'March',
  'April',
  'May',
  'June',
  'July',
  'August',
  'September',
  'October',
  'November',
  'December',
];
const _weekdaysEn = [
  'Monday',
  'Tuesday',
  'Wednesday',
  'Thursday',
  'Friday',
  'Saturday',
  'Sunday',
];

String _two(int n) => n.toString().padLeft(2, '0');
String hhmm(DateTime d) => '${_two(d.hour)}:${_two(d.minute)}';
bool _sameDay(DateTime a, DateTime b) =>
    a.year == b.year && a.month == b.month && a.day == b.day;

String shortDate(DateTime? d, {DateTime? now, bool isEn = false}) {
  if (d == null) return '';
  final n = now ?? DateTime.now();
  final diff = n.difference(d);
  if (!diff.isNegative && diff.inMinutes < 60) {
    if (diff.inMinutes <= 0) return isEn ? 'just now' : 'только что';
    return isEn ? '${diff.inMinutes}m ago' : '${diff.inMinutes} мин';
  }
  if (_sameDay(d, n)) return hhmm(d);
  if (_sameDay(d, n.subtract(const Duration(days: 1)))) {
    return isEn ? 'yesterday' : 'вчера';
  }
  if (d.year == n.year) {
    return isEn
        ? '${_monthsShortEn[d.month - 1]} ${d.day}'
        : '${d.day} ${_monthsShortRu[d.month - 1]}';
  }
  return '${_two(d.day)}.${_two(d.month)}.${d.year}';
}

String fullDate(DateTime? d, {DateTime? now, bool isEn = false}) {
  if (d == null) return '';
  final n = now ?? DateTime.now();
  if (_sameDay(d, n)) {
    return isEn ? 'today at ${hhmm(d)}' : 'сегодня в ${hhmm(d)}';
  }
  if (_sameDay(d, n.subtract(const Duration(days: 1)))) {
    return isEn ? 'yesterday at ${hhmm(d)}' : 'вчера в ${hhmm(d)}';
  }
  return isEn
      ? '${_monthsEn[d.month - 1]} ${d.day} at ${hhmm(d)}'
      : '${d.day} ${_monthsRu[d.month - 1]} в ${hhmm(d)}';
}

String dayTitle(DateTime d, {DateTime? now, bool isEn = false}) {
  final n = now ?? DateTime.now();
  if (_sameDay(d, n)) {
    return isEn
        ? 'Today, ${_monthsEn[d.month - 1]} ${d.day}'
        : 'Сегодня, ${d.day} ${_monthsRu[d.month - 1]}';
  }
  if (_sameDay(d, n.add(const Duration(days: 1)))) {
    return isEn
        ? 'Tomorrow, ${_monthsEn[d.month - 1]} ${d.day}'
        : 'Завтра, ${d.day} ${_monthsRu[d.month - 1]}';
  }
  if (_sameDay(d, n.subtract(const Duration(days: 1)))) {
    return isEn
        ? 'Yesterday, ${_monthsEn[d.month - 1]} ${d.day}'
        : 'Вчера, ${d.day} ${_monthsRu[d.month - 1]}';
  }
  return isEn
      ? '${_weekdaysEn[d.weekday - 1]}, ${_monthsEn[d.month - 1]} ${d.day}'
      : '${_weekdaysRu[d.weekday - 1]}, ${d.day} ${_monthsRu[d.month - 1]}';
}

DateTime? parseLocal(String s) => DateTime.tryParse(s.replaceFirst(' ', 'T'));

String formatEpochMs(int ms, {bool isEn = false}) {
  if (ms <= 0) return '—';
  final dt = DateTime.fromMillisecondsSinceEpoch(ms).toLocal();
  return fullDate(dt, isEn: isEn);
}
