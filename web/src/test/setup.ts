import '@testing-library/jest-dom'
import { beforeAll, afterEach } from 'vitest'

// 模拟 localStorage
const localStorageMock = {
  getItem: (key: string) => {
    return localStorageMock._store[key] || null
  },
  setItem: (key: string, value: string) => {
    localStorageMock._store[key] = value
  },
  removeItem: (key: string) => {
    delete localStorageMock._store[key]
  },
  clear: () => {
    localStorageMock._store = {}
  },
  _store: {} as Record<string, string>,
}

// 所有测试前设置
beforeAll(() => {
  Object.defineProperty(window, 'localStorage', {
    value: localStorageMock,
    writable: true,
  })
})

// 每个测试后清理
afterEach(() => {
  localStorageMock.clear()
})
