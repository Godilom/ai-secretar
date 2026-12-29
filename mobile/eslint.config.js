const expo = require('eslint-config-expo/flat');
const prettier = require('eslint-config-prettier');
const { defineConfig } = require('eslint/config');
const tseslint = require('typescript-eslint');

const pureModel = 'Правила сущностей не знают ни о React, ни о сети, ни об интерфейсе';

module.exports = defineConfig([
  { ignores: ['dist/', 'coverage/', '.expo/', 'android/', 'ios/', 'expo-env.d.ts'] },
  expo,
  { files: ['*.js'], languageOptions: { globals: { __dirname: 'readonly' } } },
  {
    files: ['**/*.{ts,tsx}'],
    extends: [tseslint.configs.strictTypeChecked, tseslint.configs.stylisticTypeChecked],
    languageOptions: { parserOptions: { projectService: true, tsconfigRootDir: __dirname } },
    rules: {
      '@typescript-eslint/consistent-type-imports': 'error',
      // React Navigation требует type, а не interface
      '@typescript-eslint/consistent-type-definitions': 'off',
      'import/order': [
        'error',
        {
          groups: ['builtin', 'external', 'internal', ['parent', 'sibling', 'index']],
          pathGroups: [{ pattern: '@/**', group: 'internal' }],
          'newlines-between': 'always',
          alphabetize: { order: 'asc', caseInsensitive: true },
        },
      ],
      'max-lines': ['error', 300],
      // Это уже проверяет сам TypeScript
      'import/namespace': 'off',
      '@typescript-eslint/no-unused-vars': ['error', { argsIgnorePattern: '^_' }],
    },
  },
  {
    // Чистая архитектура: зависимости направлены только внутрь
    files: ['src/entities/*/model/**/*.ts'],
    ignores: ['**/*.test.ts'],
    rules: {
      'no-restricted-imports': [
        'error',
        {
          patterns: [
            {
              group: ['react', 'react-native', 'react-native-*', 'expo*', '@expo/*'],
              message: pureModel,
            },
            { group: ['@tanstack/*', '@react-navigation/*'], message: pureModel },
            { group: ['@/shared/api*', '@/shared/ui*', '../api/*', '../ui/*'], message: pureModel },
          ],
        },
      ],
      'no-restricted-globals': ['error', 'fetch', 'localStorage'],
    },
  },
  {
    files: ['**/*.test.{ts,tsx}', 'tests/**', 'src/app/demo/gateway-emulator.ts'],
    rules: { 'max-lines': 'off' },
  },
  prettier,
]);
