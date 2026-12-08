<?php

namespace Database\Seeders;

use App\Models\User;
use Illuminate\Database\Seeder;
use Illuminate\Support\Facades\Hash;

/**
 * Massa de dados do teste de carga (lab-carga).
 *
 * Roda depois das migrations, só no laboratório. Use volumes parecidos com os de
 * produção: telas que são rápidas com 10 registros podem ser lentas com 100 mil.
 * Os dados devem ser sempre os mesmos (fake()->seed), para as execuções serem
 * comparáveis. As variáveis do painel chegam por env(), como LAB_USUARIOS abaixo.
 */
class LabCargaSeeder extends Seeder
{
    public function run(): void
    {
        fake()->seed(1234);

        $usuarios = (int) env('LAB_USUARIOS', 200);
        $senha = Hash::make(env('SENHA', 'password'));

        // Em lotes: insert direto é muito mais rápido que factory()->create() um a um.
        foreach (array_chunk(range(1, $usuarios), 1000) as $lote) {
            User::insert(array_map(fn (int $n) => [
                'name' => fake()->name(),
                'email' => "usuario{$n}@carga.local",
                'password' => $senha,
                'email_verified_at' => now(),
                'created_at' => now(),
                'updated_at' => now(),
            ], $lote));
        }

        // Os outros dados da aplicação, com volume realista:
        // Processo::factory()->count(50_000)->recycle(User::all())->create();
    }
}
