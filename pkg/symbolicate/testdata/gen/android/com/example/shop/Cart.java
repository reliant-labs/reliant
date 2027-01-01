package com.example.shop;

import java.util.ArrayList;
import java.util.List;

public class Cart {
    private final List<Integer> items = new ArrayList<>();

    public void add(int price) {
        items.add(price);
    }

    private int total() {
        int sum = 0;
        for (int p : items) {
            sum += p;
        }
        return sum;
    }

    public int checkout(int discount) {
        int t = total();
        if (t < discount) {
            throw new IllegalStateException("discount larger than the cart");
        }
        return t - discount;
    }
}
