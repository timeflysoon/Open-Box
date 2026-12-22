import type { Directive } from 'vue'

declare module 'vue' {
  interface GlobalDirectives {
    vTip: Directive<HTMLElement, string | HTMLElement | undefined>
  }
}

export {}
