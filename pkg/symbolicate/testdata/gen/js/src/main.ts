import { Cart } from "./cart";

function buy(n: number): number {
  const cart = new Cart();
  for (let i = 0; i < 3; i++) cart.add(n);
  return cart.checkout(n * 100);
}

try {
  console.log(buy(1));
} catch (e) {
  console.log((e as Error).stack);
}
