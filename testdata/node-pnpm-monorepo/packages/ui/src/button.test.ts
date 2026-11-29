import { button } from './button';
import { expect, test } from 'vitest';
test('button label', () => expect(button()).toBe('button'));
