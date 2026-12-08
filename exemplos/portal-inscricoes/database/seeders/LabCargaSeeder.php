<?php

namespace Database\Seeders;

use Illuminate\Database\Seeder;
use Illuminate\Support\Facades\DB;
use Illuminate\Support\Facades\Hash;

/**
 * Massa de dados de exemplo para o lab-carga: participantes, vagas e
 * inscrições em volume representativo de produção, sempre determinístico.
 *
 * O volume vem das variáveis USERS e INSCRICOES do painel.
 */
class LabCargaSeeder extends Seeder
{
    public function run(): void
    {
        $usuarios = (int) env('USERS', 30000);
        $inscricoes = (int) env('INSCRICOES', 40000);
        $hash = Hash::make(env('SENHA', 'Carga@12345'));

        DB::unprepared(sprintf("SET @n_users=%d, @n_insc=%d, @hash='%s'", $usuarios, $inscricoes, $hash));

        $sql = preg_replace('/^\s*--.*$/m', '', file_get_contents(__DIR__.'/lab-carga.sql'));
        foreach (preg_split('/;\s*$/m', $sql) as $instrucao) {
            if (trim($instrucao) === '') {
                continue;
            }
            str_starts_with(strtoupper(ltrim($instrucao)), 'ANALYZE')
                ? DB::select($instrucao)
                : DB::unprepared($instrucao);
        }

        $this->call(DatabaseSeeder::class);
    }
}
