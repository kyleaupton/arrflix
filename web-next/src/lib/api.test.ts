import { expect, test } from 'vitest'
import { fieldProblem, problemMessage } from '@/lib/api'

const problem = { type: 'about:blank', status: 422, title: 'Unprocessable Entity' }

test("a problem's message is its detail, then its title", () => {
  expect(problemMessage({ ...problem, detail: 'Name is taken' }, 'Failed')).toBe('Name is taken')
  expect(problemMessage(problem, 'Failed')).toBe('Unprocessable Entity')
})

test('anything without a message gets the fallback', () => {
  expect(problemMessage(new TypeError('Failed to fetch'), 'Failed')).toBe('Failed to fetch')
  expect(problemMessage(undefined, 'Failed')).toBe('Failed')
})

test('a field error is found by its location', () => {
  const err = { ...problem, errors: [{ location: 'body.name', message: 'Required' }] }
  expect(fieldProblem(err, 'body.name')).toBe('Required')
  expect(fieldProblem(err, 'body.url')).toBeNull()
})
