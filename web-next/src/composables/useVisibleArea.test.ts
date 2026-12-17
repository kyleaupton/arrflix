import { expect, onTestFinished, test } from 'vitest'
import { render } from '@testing-library/vue'
import { defineComponent } from 'vue'
import { useVisibleArea } from './useVisibleArea'

// jsdom has no layout to scroll.
Element.prototype.scrollIntoView = () => {}

function fakeArea() {
  const area = Object.assign(new EventTarget(), { height: 874, offsetTop: 0, scale: 1 })
  Object.defineProperty(window, 'visualViewport', { value: area, configurable: true })
  Object.defineProperty(window, 'innerHeight', { value: 874, configurable: true, writable: true })
  onTestFinished(() => void Reflect.deleteProperty(window, 'visualViewport'))
  return {
    resize(state: Partial<{ height: number; offsetTop: number; scale: number }>) {
      Object.assign(area, state)
      area.dispatchEvent(new Event('resize'))
    },
  }
}

const published = () =>
  ['--visible-height', '--keyboard'].map((name) =>
    document.documentElement.style.getPropertyValue(name),
  )

test('the space the keyboard takes is published while it is open', () => {
  const area = fakeArea()
  render(defineComponent({ setup: useVisibleArea, template: '<input />' }))
  expect(published()).toEqual(['', ''])

  // iOS can shrink the window's own height along with the visible area.
  window.innerHeight = 478
  area.resize({ height: 478 })
  expect(published()).toEqual(['478px', '396px'])

  area.resize({ height: 874 })
  expect(published()).toEqual(['', ''])
})

test("zooming in or a browser's toolbar is not a keyboard", () => {
  const area = fakeArea()
  render(defineComponent({ setup: useVisibleArea, template: '<input />' }))

  area.resize({ height: 790 })
  expect(published()).toEqual(['', ''])
  area.resize({ height: 437, scale: 2 })
  expect(published()).toEqual(['', ''])
})
