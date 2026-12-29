// Дни и часы в тестах не должны зависеть от того, где их запускают
process.env.TZ = 'Europe/Moscow';

/** @type {import('jest').Config} */
module.exports = {
  preset: 'jest-expo/android',
  moduleNameMapper: { '^@/(.*)$': '<rootDir>/src/$1' },
  testPathIgnorePatterns: ['/node_modules/', '/dist/'],
  collectCoverageFrom: ['src/**/*.{ts,tsx}', '!src/**/index.ts', '!src/**/*.test.{ts,tsx}'],
  coverageThreshold: {
    global: { statements: 90, branches: 90, functions: 90, lines: 90 },
    // Бизнес-правила — без исключений
    './src/entities/*/model/*.ts': { statements: 100, branches: 100, functions: 100, lines: 100 },
  },
};
