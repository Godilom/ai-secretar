import { useState, type ReactNode } from 'react';
import { StyleSheet, TextInput, View, type TextInputProps } from 'react-native';

import { Icon, type IconName } from './icon';
import { Text } from './text';
import { radius, useTheme } from './theme';

interface TextFieldProps extends Omit<TextInputProps, 'style' | 'placeholderTextColor'> {
  label: string;
  /** Подпись над полем. Без неё название поля услышит только экранный диктор */
  showLabel?: boolean;
  icon?: IconName;
  hint?: string | undefined;
  trailing?: ReactNode;
}

export function TextField({
  label,
  showLabel = true,
  icon,
  hint,
  trailing,
  multiline = false,
  ...input
}: TextFieldProps) {
  const theme = useTheme();
  const [isFocused, setFocused] = useState(false);

  return (
    <View style={styles.field}>
      {showLabel && (
        <Text variant="small" color="textMuted" weight="600">
          {label}
        </Text>
      )}
      <View
        style={[
          styles.box,
          { backgroundColor: theme.field, borderColor: isFocused ? theme.primary : theme.field },
        ]}
      >
        {icon && <Icon name={icon} />}
        <TextInput
          {...input}
          accessibilityLabel={label}
          multiline={multiline}
          placeholderTextColor={theme.textMuted}
          onFocus={() => {
            setFocused(true);
          }}
          onBlur={() => {
            setFocused(false);
          }}
          style={[styles.input, multiline && styles.multiline, { color: theme.text }]}
        />
        {trailing}
      </View>
      {hint !== undefined && (
        <Text variant="small" color="textMuted">
          {hint}
        </Text>
      )}
    </View>
  );
}

const styles = StyleSheet.create({
  field: { gap: 6 },
  box: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    minHeight: 50,
    paddingLeft: 14,
    paddingRight: 4,
    borderRadius: radius.medium,
    borderWidth: 1.5,
  },
  // Для браузера: minWidth не даёт полю вытолкнуть значок, outlineWidth убирает вторую рамку
  input: {
    flex: 1,
    minWidth: 0,
    fontSize: 16,
    paddingVertical: 12,
    paddingRight: 10,
    outlineWidth: 0,
  },
  multiline: { minHeight: 120, lineHeight: 23, textAlignVertical: 'top' },
});
