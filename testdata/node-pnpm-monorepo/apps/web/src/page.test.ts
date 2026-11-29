import { page } from './page';
import { expect, test } from 'vitest';
test('page label', () => expect(page()).toBe('button'));
