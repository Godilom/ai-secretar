import { useColorScheme } from 'react-native';

const light = {
  background: '#F5F5FA',
  surface: '#FFFFFF',
  field: '#EBEBF3',
  border: '#DEDEE8',
  text: '#1B1B21',
  textMuted: '#5A5A68',
  primary: '#4F46E5',
  onPrimary: '#FFFFFF',
  primarySoft: '#E4E2FF',
  onPrimarySoft: '#231A8C',
  neutralSoft: '#E6E6EF',
  onNeutralSoft: '#45454F',
  danger: '#BA1A1A',
  dangerSoft: '#FFDAD6',
  onDangerSoft: '#7A0A10',
  warningSoft: '#FFF1CC',
  onWarningSoft: '#6E4700',
  successSoft: '#DDF5E3',
  onSuccessSoft: '#1E6B37',
  toast: '#2F2F38',
  onToast: '#F3F3FA',
  toastAction: '#C0C1FF',
  overlay: 'rgba(0, 0, 0, 0.45)',
};

export type Theme = typeof light;

const dark: Theme = {
  background: '#131318',
  surface: '#1F1F25',
  field: '#2A2A32',
  border: '#34343D',
  text: '#E5E4EC',
  textMuted: '#ABAAB8',
  primary: '#C0C1FF',
  onPrimary: '#1F1A7A',
  primarySoft: '#37339C',
  onPrimarySoft: '#E2E0FF',
  neutralSoft: '#33333C',
  onNeutralSoft: '#CAC9D6',
  danger: '#FFB4AB',
  dangerSoft: '#7A1218',
  onDangerSoft: '#FFDAD6',
  warningSoft: '#3D2E00',
  onWarningSoft: '#FFD27A',
  successSoft: '#143D22',
  onSuccessSoft: '#8FE0A8',
  toast: '#E5E4EC',
  onToast: '#2F2F38',
  toastAction: '#4F46E5',
  overlay: 'rgba(0, 0, 0, 0.6)',
};

/** Тёмная тема — если она включена на устройстве */
export function useTheme(): Theme {
  return useColorScheme() === 'dark' ? dark : light;
}

export const radius = { small: 12, medium: 14, large: 18, pill: 99 };
